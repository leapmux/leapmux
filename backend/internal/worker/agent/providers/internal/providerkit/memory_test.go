package providerkit

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestJoinInertMemory(t *testing.T) {
	t.Parallel()
	input := agent.Input{Text: "Read @a.txt.", Memory: "See @b.txt."}
	assert.Equal(t, "See ＠b.txt.\n\nRead @a.txt.", JoinInertMemory(input, memory.AnyReference))
	assert.Equal(t, "See @b.txt.\n\nRead @a.txt.", JoinInertMemory(input, nil))
	assert.Equal(t, "Read @a.txt.", JoinInertMemory(agent.Input{Text: "Read @a.txt."}, memory.AnyReference))
}
