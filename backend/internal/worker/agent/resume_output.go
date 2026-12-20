package agent

import (
	"context"
	"errors"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// ResumeProof separates the provider's native observation from the file it opened.
type ResumeProof struct {
	ExpectedID, ObservedID, VerifiedHandle string
}

type resumeDecision uint8

const (
	resumePending resumeDecision = iota
	resumeVerifying
	resumeRejected
	resumeSettling
	resumeReady
	resumeSettingsFailed
)

// ResumeOutput belongs to one physical launch. The service owns the commit
// and the provider supplies the native observation.
type ResumeOutput struct {
	mu               sync.Mutex
	handle, expected string
	commit           func(ResumeProof) error
	cancel           context.CancelFunc
	state            resumeDecision
	delayed          bool
	failure          error
	done, settled    chan struct{}
	settle           func(map[string]string, []*leapmuxv1.AvailableOptionGroup) error
	continuation     func() error
	settingsDeferred bool
}

func NewResumeOutput(handle, confirmedID string, commit func(ResumeProof) error, cancel context.CancelFunc) *ResumeOutput {
	if confirmedID == "" {
		confirmedID = handle
	}
	return &ResumeOutput{handle: handle, expected: confirmedID, commit: commit, cancel: cancel, done: make(chan struct{}), settled: make(chan struct{})}
}

func (r *ResumeOutput) Done() <-chan struct{}    { return r.done }
func (r *ResumeOutput) Settled() <-chan struct{} { return r.settled }

func (s resumeDecision) pending() bool {
	return s == resumePending || s == resumeVerifying
}

func (s resumeDecision) admitted() bool {
	return s == resumeSettling || s == resumeReady || s == resumeSettingsFailed
}

func (r *ResumeOutput) AwaitFirstInput() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.pending() {
		r.delayed = true
	}
}

func (r *ResumeOutput) Decision() (admitted, delayed bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.admitted(), r.delayed && r.state.pending(), r.failure
}

// SettingsDeferred reports which path owns startup settings settlement.
func (r *ResumeOutput) SettingsDeferred() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settingsDeferred
}

func (r *ResumeOutput) SettingsReady() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state == resumeReady
}

func (r *ResumeOutput) OutputAdmitted() bool {
	admitted, _, _ := r.Decision()
	return admitted
}

func (r *ResumeOutput) Reject(err error) {
	r.mu.Lock()
	if !r.state.pending() {
		r.mu.Unlock()
		return
	}
	if err == nil {
		err = ErrResumeUnverified
	}
	r.state, r.failure = resumeRejected, err
	cancel := r.cancel
	r.commit, r.cancel, r.settle, r.continuation = nil, nil, nil, nil
	r.mu.Unlock()
	close(r.done)
	close(r.settled)
	if cancel != nil {
		cancel()
	}
}

// CommitIfPending runs only inside the service's transcript lock. Reject
// can win before the transaction begins, never halfway through it.
func (r *ResumeOutput) CommitIfPending(store func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != resumeVerifying {
		return ErrResumeUnverified
	}
	if err := store(); err != nil {
		return err
	}
	r.state = resumeReady
	if r.settingsDeferred {
		r.state = resumeSettling
	}
	return nil
}

func (r *ResumeOutput) Confirm(proof ResumeProof) error {
	r.mu.Lock()
	if r.state != resumePending {
		r.mu.Unlock()
		return ErrResumeUnverified
	}
	r.state = resumeVerifying
	commit := r.commit
	r.mu.Unlock()
	if commit == nil || r.expected == "" || r.handle == "" || proof.ObservedID != r.expected || proof.ExpectedID != r.expected {
		r.Reject(ErrResumeUnverified)
		return ErrResumeUnverified
	}
	if err := commit(proof); err != nil {
		r.Reject(err)
		return err
	}
	r.mu.Lock()
	if !r.state.admitted() {
		r.mu.Unlock()
		r.Reject(ErrResumeUnverified)
		return ErrResumeUnverified
	}
	continuation, cancel := r.continuation, r.cancel
	r.commit, r.cancel, r.continuation, r.settle = nil, nil, nil, nil
	r.mu.Unlock()
	close(r.done)
	if continuation == nil {
		close(r.settled)
		return nil
	}
	// Settings publication can call back into the reader.
	go func() {
		err := continuation()
		r.mu.Lock()
		r.state = resumeReady
		if err != nil {
			r.state, r.failure = resumeSettingsFailed, err
		}
		r.mu.Unlock()
		close(r.settled)
		if err != nil && cancel != nil {
			cancel()
		}
	}()
	return nil
}

func (r *ResumeOutput) OnDeferredSettings(settle func(map[string]string, []*leapmuxv1.AvailableOptionGroup) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settle = settle
}

func (r *ResumeOutput) deferSettings(options map[string]string, groups []*leapmuxv1.AvailableOptionGroup) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.state {
	case resumeRejected:
		return false, r.failure
	case resumeSettling, resumeReady, resumeSettingsFailed:
		return false, nil
	case resumePending, resumeVerifying:
		if !r.delayed {
			return false, ErrResumeUnverified
		}
		settle := r.settle
		if settle == nil {
			return false, errors.New("no settings handler for the pending session")
		}
		r.settingsDeferred = true
		r.continuation = func() error { return settle(options, groups) }
		return true, nil
	}
	return false, ErrResumeUnverified
}

// ConfirmOpenedFile reconciles a provider's reported ID with the file
// it actually opened. The provider owns the header format.
func (r *ResumeOutput) ConfirmOpenedFile(id, path string, readID func(string) (string, error)) (string, error) {
	if path != "" {
		observed, err := readID(path)
		if err != nil {
			return "", err
		}
		if id != "" && id != observed {
			return "", ErrResumeUnverified
		}
		id = observed
	}
	if err := r.Confirm(ResumeProof{ExpectedID: id, ObservedID: id, VerifiedHandle: path}); err != nil {
		return "", err
	}
	return id, nil
}

// CheckFileArgument compares the exact resolved argument and the header
// observed immediately before launch with the original selection.
func (r *ResumeOutput) CheckFileArgument(handle string, read func(string) (string, error), file bool) error {
	if handle != r.handle {
		return ErrResumeUnverified
	}
	if !file {
		return nil
	}
	id, err := read(handle)
	if err != nil {
		return err
	}
	if id == "" || id != r.expected || id == handle {
		return ErrResumeUnverified
	}
	return nil
}
