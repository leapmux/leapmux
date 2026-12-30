package hermes

import "regexp"

// memoryReferences matches a reference that Hermes replaces by the content of a file or of a web page,
// such as "@file:notes.txt" or "@diff". Hermes also refuses the whole message when the content is too
// long. Hermes itself writes the full-width sign into a text that it adds.
var memoryReferences = regexp.MustCompile(`^@(?:(?:diff|staged)\b|[A-Za-z][A-Za-z0-9_-]*:)`)
