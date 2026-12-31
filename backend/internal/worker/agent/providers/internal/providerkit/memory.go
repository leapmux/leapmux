package providerkit

import (
	"regexp"
	"strings"

	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	memoryCloseTag     = "</leapmux-memory>"
	inertReferenceNote = "\nNote: LeapMux replaced some \"@\" signs above with \"＠\" so this program does not expand them as file references. Use \"@\" when you edit an entry with --replace."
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
	inert := memory.InertReferences(input.Memory, reference)
	if inert != input.Memory && strings.HasSuffix(inert, memoryCloseTag) {
		inert = strings.TrimSuffix(inert, memoryCloseTag) + inertReferenceNote + "\n" + memoryCloseTag
	}
	input.Memory = inert
	return JoinMemory(input)
}

// AppendInertMemory is AppendMemory with file references inside the memory block
// made inert, so a leading slash command stays at byte 0 of the prompt text.
func AppendInertMemory(input agent.Input, reference *regexp.Regexp) string {
	inert := memory.InertReferences(input.Memory, reference)
	if inert != input.Memory && strings.HasSuffix(inert, memoryCloseTag) {
		inert = strings.TrimSuffix(inert, memoryCloseTag) + inertReferenceNote + "\n" + memoryCloseTag
	}
	input.Memory = inert
	return AppendMemory(input)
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
