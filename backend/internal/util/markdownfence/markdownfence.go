// Package markdownfence gives the fence of a Markdown code block around a text that LeapMux did not write.
package markdownfence

import "strings"

// For returns a fence of backticks that nothing in content can close. It is one backtick longer than the longest run of
// backticks in content, and has at least three, which is the minimum of Markdown.
//
// A code span has no such minimum, so this fence is only for a block.
func For(content string) string {
	longest, run := 0, 0
	for i := range len(content) {
		if content[i] != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return strings.Repeat("`", max(3, longest+1))
}
