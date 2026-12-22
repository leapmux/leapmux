package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// guideTopicText returns the Markdown that `leapmux guide <id>` prints, or the
// whole guide for an empty id.
func guideTopicText(t *testing.T, id string) string {
	t.Helper()
	args := []string{"guide"}
	if id != "" {
		args = append(args, id)
	}
	markdown, ok := runControl(t, args...).Data(t)["guide"].(string)
	require.True(t, ok)
	require.NotEmpty(t, markdown)
	return markdown
}

func TestGuidePrintsTheTextOfTheSkill(t *testing.T) {
	skill, ok := skills.Lookup("leapmux")
	require.True(t, ok)

	assert.Equal(t, skill.Body(), guideTopicText(t, ""))
	text := runControlText(t, "guide")
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	assert.Equal(t, skill.Body(), text.Stdout)
	assert.NotContains(t, text.Stdout, "description: ", "the guide omits the front matter")
}

func TestGuideTopicsHoldEverySectionAndReferenceOfTheSkill(t *testing.T) {
	skill, ok := skills.Lookup("leapmux")
	require.True(t, ok)

	topics, ok := runControl(t, "guide", "--topics").Data(t)["topics"].([]any)
	require.True(t, ok)
	references := make(map[string]bool, len(skill.References))
	for _, name := range skill.References {
		references[name] = true
	}
	topicID := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	seen := make(map[string]bool)
	var sections strings.Builder
	for _, value := range topics {
		metadata, ok := value.(map[string]any)
		require.True(t, ok)
		id, ok := metadata["id"].(string)
		require.True(t, ok)
		title, ok := metadata["title"].(string)
		require.True(t, ok)
		assert.Regexp(t, topicID, id)
		assert.False(t, seen[id], "guide topic %q appears twice", id)
		seen[id] = true

		markdown := guideTopicText(t, id)
		heading, _, _ := strings.Cut(markdown, "\n")
		if references[id] {
			reference, ok := skill.Reference(id)
			require.True(t, ok)
			assert.Equal(t, normalizeLF(reference.Content), markdown)
			assert.Equal(t, "# "+title, heading)
			continue
		}
		assert.Regexp(t, `^## ([0-9]+\. )?`+regexp.QuoteMeta(title)+`$`, heading)
		sections.WriteString(markdown)
	}
	for name := range references {
		assert.True(t, seen[name], "the reference %q is no topic", name)
	}
	body := skill.Body()
	require.NotEmpty(t, sections.String())
	assert.True(t, strings.HasSuffix(body, sections.String()), "the sections hold the text after the first heading, in its order")
	assert.NotContains(t, strings.TrimSuffix(body, sections.String()), "\n## ")

	// internal/worker/browser/pickblock.go prints `leapmux guide browser`.
	assert.True(t, seen["browser"])
	assert.True(t, seen["safety"])
}

func TestNewAgentGuideCutsOnlyAtSectionHeadings(t *testing.T) {
	t.Parallel()

	const frontMatter = "---\nname: demo\ndescription: hello\n---\n\n"
	document := func(body string) skills.Skill {
		return skills.Skill{Files: []skills.SkillFile{{RelPath: "SKILL.md", Content: frontMatter + body}}}
	}
	type topic struct{ id, title, markdown string }
	for _, tc := range []struct {
		name  string
		skill skills.Skill
		want  []topic
	}{
		{
			name:  "a heading in a code fence",
			skill: document("# Demo\n\n## 1. First part\n\n````markdown\n```\n## Not a section\n```\n## Nor this\n````\n\n## 2. JSON, and more\n\nText.\n"),
			want: []topic{
				{"first-part", "First part", "## 1. First part\n\n````markdown\n```\n## Not a section\n```\n## Nor this\n````\n\n"},
				{"json-and-more", "JSON, and more", "## 2. JSON, and more\n\nText.\n"},
			},
		},
		{
			name:  "headings of other levels",
			skill: document("# Demo\n\n## Safety\n\n### Requests\n\nText.\n"),
			want:  []topic{{"safety", "Safety", "## Safety\n\n### Requests\n\nText.\n"}},
		},
		{
			name:  "CRLF line endings",
			skill: document(strings.ReplaceAll("# Demo\n\n## One\n\nText.\n\n## Two\n", "\n", "\r\n")),
			want:  []topic{{"one", "One", "## One\n\nText.\n\n"}, {"two", "Two", "## Two\n"}},
		},
		{name: "no section", skill: document("# Demo\n\nText.\n")},
		{
			name: "references after the sections",
			skill: skills.Skill{
				Files: []skills.SkillFile{
					{RelPath: "SKILL.md", Content: frontMatter + "# Demo\n\n## One\n"},
					{RelPath: "references/no-title.md", Content: "Text.\n"},
					{RelPath: "references/two.md", Content: "# Second file\r\n\r\n## Part\r\n"},
				},
				References: []string{"no-title", "two"},
			},
			want: []topic{
				{"one", "One", "## One\n"},
				{"no-title", "no-title", "Text.\n"},
				{"two", "Second file", "# Second file\n\n## Part\n"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			guide := newAgentGuide(tc.skill)
			var got []topic
			for _, item := range guide.topics {
				got = append(got, topic{item.ID, item.Title, item.markdown})
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGuideTopicIndexPrintsTitles(t *testing.T) {
	index := runControlText(t, "guide", "--topics")
	require.Equal(t, cli.ExitOK, index.Code, index.Stderr)
	assert.Contains(t, index.Stdout, "TOPIC")
	assert.Contains(t, index.Stdout, "Select a target")
	assert.NotContains(t, index.Stdout, "3. Select a target", "an index holds no section number")
	assert.NotContains(t, index.Stdout, "unique prefix")
}

func TestGuideRejectsUnknownOrContradictoryTopicSelection(t *testing.T) {
	notFound := runControl(t, "guide", "unknown-topic").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, notFound.Message, "unknown-topic")
	assert.Contains(t, notFound.Hints, "run leapmux guide --topics to list topics")
	runControl(t, "guide", "safety", "--topics").requireFailure(t, cli.CodeUsage)
	runControl(t, "guide", "").requireFailure(t, cli.CodeUsage)
}

func TestGuideCanonicalAliasesResolveOnCommandTree(t *testing.T) {
	aliasSpanRe := regexp.MustCompile(`Stable aliases \(([^)]+)\)`)
	span := aliasSpanRe.FindStringSubmatch(guideTopicText(t, "command-details"))
	require.Len(t, span, 2, "command-details.md must document Stable aliases (...)")

	tokenRe := regexp.MustCompile("`([^`]+)`")
	matches := tokenRe.FindAllStringSubmatch(span[1], -1)
	require.NotEmpty(t, matches)

	registered := map[string]bool{}
	walkCommands(NewCommand(), func(c *cobra.Command) {
		for _, alias := range c.Aliases {
			registered[alias] = true
		}
	})

	checked := 0
	for _, m := range matches {
		alias := strings.TrimSpace(m[1])
		if alias == "lmx" {
			continue
		}
		checked++
		assert.Truef(t, registered[alias], "canonical alias %q documented in command-details.md does not match any command or subcommand on NewCommand()", alias)
	}
	assert.GreaterOrEqual(t, checked, 20, "expected to verify every documented command alias")
}

// The skill, the reference page of the site, and the Go constants list the
// same exit codes.
func TestExitCodeTextsListEveryExitCode(t *testing.T) {
	t.Parallel()

	codes := exitCodeConstants(t)
	require.Contains(t, codes, "0")
	require.Contains(t, codes, "130")

	line := regexp.MustCompile(`(?m)^\*\*Exit codes\.\*\*.*$`).FindString(guideTopicText(t, "files-json-replies-and-safe-retries"))
	line, _, _ = strings.Cut(line, "[Command details]")
	assert.ElementsMatch(t, codes, submatches("`([0-9]+)` ", line), "the exit codes of SKILL.md")

	page, err := os.ReadFile(testutil.RepoPath(t, "site", "content", "docs", "reference", "cli-reference.md"))
	require.NoError(t, err)
	_, section, found := strings.Cut(normalizeLF(string(page)), "\n## Exit codes\n")
	require.True(t, found)
	section, _, _ = strings.Cut(section, "\n## ")
	// Code 5 has one row for each group of causes.
	listed := slices.Compact(submatches(`(?m)^\| ([0-9]+) \|`, section))
	assert.ElementsMatch(t, codes, listed, "the exit codes of cli-reference.md")
}

// exitCodeConstants returns the values of the Exit* constants of internal/cli.
func exitCodeConstants(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "*.go"))
	require.NoError(t, err)
	var values []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			group, ok := decl.(*ast.GenDecl)
			if !ok || group.Tok != token.CONST {
				continue
			}
			for _, spec := range group.Specs {
				constant, ok := spec.(*ast.ValueSpec)
				if !ok || !strings.HasPrefix(constant.Names[0].Name, "Exit") {
					continue
				}
				require.Len(t, constant.Values, 1, "%s has a value of its own", constant.Names[0].Name)
				literal, ok := constant.Values[0].(*ast.BasicLit)
				require.True(t, ok, "%s is a plain number", constant.Names[0].Name)
				values = append(values, literal.Value)
			}
		}
	}
	return values
}

// command-details.md lists each command that --allow-self applies to.
func TestGuideListsEveryCommandThatProtectsTheOwnTab(t *testing.T) {
	t.Parallel()

	bullet := regexp.MustCompile(`(?m)^- \*\*Your own tab:\*\*.*$`).FindString(guideTopicText(t, "command-details"))
	require.NotEmpty(t, bullet)
	var documented []string
	for _, span := range submatches("`([^`]+)`", bullet) {
		command, _, _ := strings.Cut(span, " --")
		if !strings.HasPrefix(command, "--") {
			documented = append(documented, command)
		}
	}

	root := NewCommand()
	var guarded []string
	walkCommands(root, func(c *cobra.Command) {
		if c.Flags().Lookup(allowSelfFlag) != nil {
			guarded = append(guarded, strings.TrimPrefix(c.CommandPath(), root.CommandPath()+" "))
		}
	})
	require.NotEmpty(t, guarded)
	assert.ElementsMatch(t, guarded, documented)
}

func walkCommands(c *cobra.Command, visit func(*cobra.Command)) {
	visit(c)
	for _, sub := range c.Commands() {
		walkCommands(sub, visit)
	}
}

// submatches returns the first group of each match of pattern in text.
func submatches(pattern, text string) []string {
	var out []string
	for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
		out = append(out, match[1])
	}
	return out
}

func normalizeLF(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// guideBrowserCommand matches a browser command and any shell substitution
// that opens before it. It stops at a code span, comment, pipe or newline.
var guideBrowserCommand = regexp.MustCompile("(\\$\\()?leapmux browser([^`#|\n]*)")

// Every `leapmux browser` command that the guide shows runs a leaf of the
// browser group with full command names, and every flag of it is one that the
// leaf takes. A renamed leaf or flag then fails here instead of in the guide
// that an agent copies from. A placeholder such as <url> stands for a value.
func TestGuideBrowserCommandsRunRealLeaves(t *testing.T) {
	root := NewCommand()
	checked := 0
	for _, match := range guideBrowserCommand.FindAllStringSubmatch(guideTopicText(t, "browser"), -1) {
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
