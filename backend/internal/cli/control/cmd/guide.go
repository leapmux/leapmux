package cmd

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/text"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/skills"
)

// guideSkillName is the skill that `leapmux guide` prints. The guide has no
// text of its own. An agent that loads the skill and an agent that runs the
// command then read the same rules.
const guideSkillName = "leapmux"

// guideTopicSeparators matches the characters of a title that a topic ID
// replaces with a hyphen.
var guideTopicSeparators = regexp.MustCompile(`[^a-z0-9]+`)

// guideSectionNumber matches the number that starts a section title of
// SKILL.md. A topic omits it, so a new section renames no other topic.
var guideSectionNumber = regexp.MustCompile(`^[0-9]+\. `)

type guideTopic struct {
	ID       string `json:"id" table:"TOPIC"`
	Title    string `json:"title" table:"TITLE"`
	markdown string
}

type guideIndex struct {
	Topics []guideTopic `json:"topics"`
}

func (g guideIndex) QuietLines() []string {
	out := make([]string, 0, len(g.Topics))
	for _, t := range g.Topics {
		out = append(out, t.ID)
	}
	return out
}

// agentGuide is the text of a skill, cut into topics.
type agentGuide struct {
	// text is SKILL.md without its front matter.
	text string
	// topics holds each section of text, and then each reference of the skill.
	topics []guideTopic
}

// loadAgentGuide reads the guide from the skill that this binary embeds.
var loadAgentGuide = sync.OnceValue(func() agentGuide {
	skill, ok := skills.Lookup(guideSkillName)
	if !ok {
		panic("guide: the binary embeds no skill " + guideSkillName)
	}
	return newAgentGuide(skill)
})

// newAgentGuide makes a topic of each "## " section of SKILL.md, and of each
// file in references/. The ID of a section is its title in lower case with
// hyphens. The ID of a reference is its file name.
func newAgentGuide(skill skills.Skill) agentGuide {
	guide := agentGuide{text: skill.Body()}
	var sections []guideHeading
	for _, heading := range guideHeadings(guide.text) {
		if heading.level == 2 {
			sections = append(sections, heading)
		}
	}
	for i, section := range sections {
		end := len(guide.text)
		if i+1 < len(sections) {
			end = sections[i+1].start
		}
		title := guideSectionNumber.ReplaceAllString(section.title, "")
		guide.topics = append(guide.topics, guideTopic{
			ID:       strings.Trim(guideTopicSeparators.ReplaceAllString(strings.ToLower(title), "-"), "-"),
			Title:    title,
			markdown: guide.text[section.start:end],
		})
	}
	for _, name := range skill.References {
		reference, _ := skill.Reference(name)
		topic := guideTopic{ID: name, Title: name, markdown: strings.ReplaceAll(reference.Content, "\r\n", "\n")}
		if headings := guideHeadings(topic.markdown); len(headings) > 0 {
			topic.Title = headings[0].title
		}
		guide.topics = append(guide.topics, topic)
	}
	return guide
}

type guideHeading struct {
	level int
	// start is the offset of the line that holds the heading.
	start int
	title string
}

// guideHeadings lists the headings of a document. The parser tells a heading
// from a line of a code block that starts with "#".
func guideHeadings(markdown string) []guideHeading {
	source := []byte(markdown)
	var headings []guideHeading
	for node := markdownParser.Parse(text.NewReader(source)).FirstChild(); node != nil; node = node.NextSibling() {
		heading, ok := node.(*ast.Heading)
		if !ok || heading.Lines().Len() == 0 {
			continue
		}
		line := heading.Lines().At(0)
		headings = append(headings, guideHeading{
			level: heading.Level,
			start: strings.LastIndexByte(markdown[:line.Start], '\n') + 1,
			title: strings.TrimSpace(string(line.Value(source))),
		})
	}
	return headings
}

func newGuideCommand() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use:   "guide [topic]",
		Short: "Print the guide for an agent that drives LeapMux",
		Long: `Print the guide for an agent that drives LeapMux. It is the text of the
"leapmux" skill. A topic is one section of this text, or one reference file of
the skill.`,
		Args: map[string]string{"topic": "a topic ID from --topics"},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("topics", false, "list the available guide topics")
		},
		Examples: []cli.Example{
			{Command: "leapmux guide"},
			{Command: "leapmux guide --topics --json"},
			{Command: "leapmux guide safety"},
		},
		Complete: func(cmd *cobra.Command, _ cli.ArgSpec, prefix string) ([]string, cobra.ShellCompDirective) {
			var matches []string
			if list, _ := cmd.Flags().GetBool("topics"); !list {
				for _, topic := range loadAgentGuide().topics {
					if strings.HasPrefix(topic.ID, prefix) {
						matches = append(matches, topic.ID+"\t"+topic.Title)
					}
				}
			}
			return matches, cobra.ShellCompDirectiveNoFileComp
		},
		Run: func(inv *cli.Invocation) (any, error) {
			if boolFlag(inv, "topics") {
				if inv.HasArg("topic") {
					return nil, cli.Usagef("omit the topic when using --topics")
				}
				return guideIndex{Topics: loadAgentGuide().topics}, nil
			}
			if !inv.HasArg("topic") {
				return guideText(loadAgentGuide().text), nil
			}
			id := inv.Arg("topic")
			if strings.TrimSpace(id) == "" {
				return nil, cli.Usagef("the guide topic is empty")
			}
			for _, topic := range loadAgentGuide().topics {
				if topic.ID == id {
					return guideText(topic.markdown), nil
				}
			}
			return nil, cli.Newf(cli.CodeNotFound, "no guide topic %q", id).
				WithHint("run leapmux guide --topics to list topics")
		},
	})
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", "via-worker")
	return cmd
}

// guideText is the guide in a result. Its text form is the Markdown as it
// is; JSON carries it as one string.
type guideText string

func (g guideText) RenderText(w io.Writer) error {
	_, err := io.WriteString(w, string(g))
	return err
}

// MarshalJSON encodes the guide as {"guide": "<markdown>"}, so the result is
// an object like every other result.
func (g guideText) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"guide": string(g)})
}
