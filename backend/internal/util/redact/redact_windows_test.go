package redact_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/redact"
)

func TestRedactorWindowsHomeDirectoryBoundaries(t *testing.T) {
	t.Parallel()

	r := redact.New(`C:\Users\Ada`, nil)

	assert.Equal(t, "~", r.Path(`C:\Users\Ada`))
	assert.Equal(t, "~/x", r.Path(`c:/users/ada/x`))
	assert.Equal(t, `C:\Users\Adam`, r.Path(`C:\Users\Adam`))

	assert.Equal(t, `open ~ and ~/x not C:\Users\Adam`, r.Text(`open C:\Users\Ada and c:/users/ada/x not C:\Users\Adam`))
}
