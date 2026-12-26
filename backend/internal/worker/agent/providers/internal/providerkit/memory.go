package providerkit

import (
	"regexp"

	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// JoinMemory returns the text of an input with the block of the shared memory before it, for a
// provider whose message has one text only.
//
// Join the two before the provider stores the text for a later comparison, such as with the echo of
// the message. The program repeats what it got, and not what the user wrote.
func JoinMemory(input agent.Input) string { return join(input.Memory, input.Text) }

// AppendMemory is JoinMemory with the block behind the text, for a program that makes the title of a
// session out of the first characters of a message.
func AppendMemory(input agent.Input) string { return join(input.Text, input.Memory) }

// JoinInertMemory is JoinMemory for a program that replaces a reference in a message, such as
// "@notes.txt", by the content of the file. The references in the memory become inert, and the ones in
// the text of the user stay. Without a pattern, it is JoinMemory.
func JoinInertMemory(input agent.Input, reference *regexp.Regexp) string {
	input.Memory = memory.InertReferences(input.Memory, reference)
	return JoinMemory(input)
}

func join(first, second string) string {
	switch {
	case first == "":
		return second
	case second == "":
		return first
	default:
		return first + "\n\n" + second
	}
}
