package agent

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// An output error is a failure only when no queue holds the write: a queue
// retries a write that it retains, and a flush in progress owns a write that
// it has not finished.
func TestOutputFailed(t *testing.T) {
	t.Parallel()
	refused := errors.New("the store refused the write")
	for name, tc := range map[string]struct {
		err    error
		failed bool
	}{
		"no error":                          {nil, false},
		"a refused write":                   {refused, true},
		"a wrapped refused write":           {fmt.Errorf("persist: %w", refused), true},
		"a retained write":                  {&PendingOutputError{}, false},
		"a retained write that failed":      {&PendingOutputError{Err: refused}, false},
		"a wrapped retained write":          {fmt.Errorf("persist: %w", &PendingOutputError{Err: refused}), false},
		"a write that a flush owns":         {ErrOutputInFlight, false},
		"a wrapped write that a flush owns": {fmt.Errorf("flush: %w", ErrOutputInFlight), false},
	} {
		assert.Equal(t, tc.failed, OutputFailed(tc.err), name)
	}
}
