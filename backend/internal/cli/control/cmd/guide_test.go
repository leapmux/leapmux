package cmd

import (
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
)

func TestGuideTopicsMatchTheEmbeddedSections(t *testing.T) {
	full := runControl(t, "guide").Data(t)
	whole, ok := full["guide"].(string)
	require.True(t, ok)

	index := runControl(t, "guide", "--topics").Data(t)
	topics, ok := index["topics"].([]any)
	require.True(t, ok)
	require.Len(t, topics, 6)
	seen := make(map[string]bool)
	for _, value := range topics {
		metadata, ok := value.(map[string]any)
		require.True(t, ok)
		id, ok := metadata["id"].(string)
		require.True(t, ok)
		require.NotEmpty(t, id)
		assert.False(t, seen[id], "guide topic %q appears twice", id)
		seen[id] = true
		title, ok := metadata["title"].(string)
		require.True(t, ok)
		selection := runControl(t, "guide", id).Data(t)
		markdown, ok := selection["guide"].(string)
		require.True(t, ok)
		assert.Contains(t, markdown, "## "+title+"\n")
		assert.Contains(t, whole, markdown)
		assert.NotEqual(t, whole, markdown)
	}
	assert.True(t, seen["targets"])
	assert.True(t, seen["tasks"])
	assert.True(t, seen["browser"])
	assert.NotContains(t, whole, "<!-- topic:")
}

func TestGuideTopicIndexPrintsTitles(t *testing.T) {
	index := runControlText(t, "guide", "--topics")
	require.Equal(t, cli.ExitOK, index.Code, index.Stderr)
	assert.Contains(t, index.Stdout, "TOPIC")
	assert.Contains(t, index.Stdout, "How a command finds its object")
	assert.NotContains(t, index.Stdout, "ambiguous_target")
}

func TestGuideRejectsUnknownOrContradictoryTopicSelection(t *testing.T) {
	notFound := runControl(t, "guide", "unknown-topic").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, notFound.Message, "unknown-topic")
	assert.Contains(t, notFound.Hints, "run leapmux guide --topics to list topics")
	runControl(t, "guide", "targets", "--topics").requireFailure(t, cli.CodeUsage)
	runControl(t, "guide", "").requireFailure(t, cli.CodeUsage)
}

func TestGuideCanonicalAliasesResolveOnCommandTree(t *testing.T) {
	full := runControl(t, "guide").Data(t)
	guideText, ok := full["guide"].(string)
	require.True(t, ok)

	aliasSpanRe := regexp.MustCompile(`(?s)Stable\s+aliases\s+\(([^)]+)\)`)
	span := aliasSpanRe.FindStringSubmatch(guideText)
	require.Len(t, span, 2, "agent-guide.md must document Stable aliases (...)")

	tokenRe := regexp.MustCompile("`([^`]+)`")
	matches := tokenRe.FindAllStringSubmatch(span[1], -1)
	require.NotEmpty(t, matches)

	registered := map[string]bool{}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		for _, alias := range c.Aliases {
			registered[alias] = true
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewCommand())

	checked := 0
	for _, m := range matches {
		alias := strings.TrimSpace(m[1])
		if alias == "lmx" {
			continue
		}
		checked++
		assert.Truef(t, registered[alias], "canonical alias %q documented in agent-guide.md does not match any command or subcommand on NewCommand()", alias)
	}
	assert.GreaterOrEqual(t, checked, 20, "expected to verify every documented command alias")
}

// guideBrowserCommand matches a browser command and any shell substitution
// that opens before it. It stops at a code span, comment, pipe or newline.
var guideBrowserCommand = regexp.MustCompile("(\\$\\()?leapmux browser([^`#|\n]*)")

// Every `leapmux browser` command that the guide shows runs a leaf of the
// browser group with full command names, and every flag of it is one that the
// leaf takes. A renamed leaf or flag then fails here instead of in the guide
// that an agent copies from. A placeholder such as <url> stands for a value.
func TestGuideBrowserCommandsRunRealLeaves(t *testing.T) {
	full := runControl(t, "guide").Data(t)
	guideText, ok := full["guide"].(string)
	require.True(t, ok)

	root := NewCommand()
	checked := 0
	for _, match := range guideBrowserCommand.FindAllStringSubmatch(guideText, -1) {
		args := strings.TrimSpace(match[2])
		if match[1] != "" {
			args = strings.TrimSuffix(args, ")")
		}
		words, err := splitShellWords(args)
		if !assert.NoErrorf(t, err, "the guide's %q does not split", match[0]) || len(words) == 0 {
			// The group itself, named in prose, runs no leaf.
			continue
		}
		leaf, rest, err := root.Find(append([]string{"browser"}, words...))
		if !assert.NoErrorf(t, err, "the guide's %q", match[0]) {
			continue
		}
		if !assert.Truef(t, leaf.Runnable(), "the guide's %q runs no browser command", match[0]) {
			continue
		}
		assert.NoErrorf(t, clitest.CloneCommandFlags(leaf, true).Parse(rest), "the guide's %q has a flag that %s does not take", match[0], leaf.CommandPath())
		checked++
	}
	assert.GreaterOrEqual(t, checked, 25, "the sweep reaches the commands of the browser topic")
}
