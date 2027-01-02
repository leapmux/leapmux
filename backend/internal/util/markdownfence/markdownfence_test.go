package markdownfence

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ content, want string }{
		"an empty text":                   {"", "```"},
		"no backtick":                     {"func main() {}", "```"},
		"a run of 2":                      {"a ``b`` c", "```"},
		"a run of 3 at the start":         {"```go\ncode\n```", "````"},
		"a run of 6 at the end":           {"text\n``````", "```````"},
		"many short runs":                 {"` ` `` ` ``", "```"},
		"the longest run is not the last": {"```` ``` `", "`````"},
		"a run between other characters":  {"é````é", "`````"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, For(tc.content))
			assert.NotContains(t, tc.content, For(tc.content))
		})
	}
}
