package agent

import (
	"context"
	"fmt"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResumeOutputDecision(t *testing.T) {
	t.Parallel()
	for _, result := range []string{"match", "mismatch", "cancel", "store", "duplicate", "wrong file"} {
		t.Run(result, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var r *ResumeOutput
			writes := 0
			r = NewResumeOutput("path", "thread", func(proof ResumeProof) error {
				close(entered)
				<-release
				return r.CommitIfPending(func() error {
					if result == "store" {
						return assert.AnError
					}
					writes++
					return nil
				})
			}, cancel)
			r.AwaitFirstInput()
			proof := ResumeProof{ExpectedID: "thread", ObservedID: "thread", VerifiedHandle: "path"}
			if result == "mismatch" {
				proof.ObservedID = "other"
			}
			if result == "wrong file" {
				proof.ExpectedID = "other"
			}
			done := make(chan error, 1)
			go func() { done <- r.Confirm(proof) }()
			if result != "mismatch" && result != "wrong file" {
				<-entered
				assert.False(t, r.OutputAdmitted())
				if result == "cancel" {
					r.Reject(context.Canceled)
				}
				if result == "duplicate" {
					require.Error(t, r.Confirm(proof))
				}
			}
			close(release)
			err := <-done
			<-r.Done()
			if result == "match" || result == "duplicate" {
				require.NoError(t, err)
				r.Reject(assert.AnError)
				require.True(t, r.OutputAdmitted())
				assert.True(t, r.SettingsReady())
				assert.Equal(t, 1, writes)
				assert.NoError(t, ctx.Err())
			} else {
				require.Error(t, err)
				require.False(t, r.OutputAdmitted())
				assert.Zero(t, writes)
				assert.Error(t, ctx.Err())
			}
		})
	}
}

func TestResumeOutputDeferredSettlement(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var decision *ResumeOutput
			decision = NewResumeOutput("file", "thread", func(ResumeProof) error {
				return decision.CommitIfPending(func() error { return nil })
			}, cancel)
			started, release := make(chan struct{}), make(chan struct{})
			decision.OnDeferredSettings(func(values map[string]string, groups []*leapmuxv1.AvailableOptionGroup) error {
				assert.True(t, decision.OutputAdmitted())
				assert.False(t, decision.SettingsReady())
				assert.Equal(t, "choice", values["model"])
				close(started)
				<-release
				if fail {
					return assert.AnError
				}
				return nil
			})
			decision.AwaitFirstInput()
			delayed, err := decision.deferSettings(map[string]string{"model": "choice"}, nil)
			require.NoError(t, err)
			require.True(t, delayed)
			require.NoError(t, decision.Confirm(ResumeProof{ExpectedID: "thread", ObservedID: "thread"}))
			<-started
			select {
			case <-decision.Done():
			default:
				t.Error("identity admission did not finish")
			}
			select {
			case <-decision.Settled():
				t.Error("settings finished before the handler returned")
			default:
			}
			decision.Reject(context.Canceled)
			assert.NoError(t, ctx.Err())
			assert.False(t, decision.SettingsReady())
			close(release)
			<-decision.Settled()
			admitted, waiting, failure := decision.Decision()
			require.True(t, admitted)
			require.False(t, waiting)
			assert.Equal(t, !fail, decision.SettingsReady())
			if fail {
				assert.ErrorIs(t, failure, assert.AnError)
				<-ctx.Done()
			} else {
				assert.NoError(t, failure)
			}
		})
	}
}

func TestConfirmOpenedFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reported, path, header string
		valid                  bool
	}{
		{"saved", "file", "saved", true}, {"", "file", "saved", true}, {"saved", "", "", true},
		{"foreign", "file", "saved", false}, {"saved", "file", "foreign", false}, {"saved", "file", "", false},
	} {
		var decision *ResumeOutput
		decision = NewResumeOutput("file", "saved", func(p ResumeProof) error {
			assert.Equal(t, tc.path, p.VerifiedHandle)
			return decision.CommitIfPending(func() error { return nil })
		}, nil)
		id, err := decision.ConfirmOpenedFile(tc.reported, tc.path, func(path string) (string, error) {
			assert.Equal(t, "file", path)
			if tc.header == "" {
				return "", assert.AnError
			}
			return tc.header, nil
		})
		assert.Equal(t, tc.valid, decision.OutputAdmitted())
		if tc.valid {
			require.NoError(t, err)
			assert.Equal(t, "saved", id)
		} else {
			require.Error(t, err)
			assert.Empty(t, id)
		}
	}
}
