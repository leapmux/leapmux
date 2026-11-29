package testutil

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Receive waits for the next value of ch and returns it. A closed ch gives its
// zero value at once. When the deadline of DeadlineContext comes first, it
// fails the test with a message that states what, the thing that the test
// waited for.
func Receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-DeadlineContext(t).Done():
		require.FailNow(t, "timed out waiting for "+what)
		panic("unreachable")
	}
}
