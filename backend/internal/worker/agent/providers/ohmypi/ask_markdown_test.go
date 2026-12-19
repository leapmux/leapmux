package ohmypi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// askUnstyledList is a list of items of no style.
func askUnstyledList(items ...string) []askStyledText {
	styled := make([]askStyledText, len(items))
	for index, item := range items {
		styled[index] = askUnstyled(item)
	}
	return styled
}

// askUnstyledRows is the rows of a table of cells of no style.
func askUnstyledRows(rows ...[]string) [][]askStyledText {
	styled := make([][]askStyledText, len(rows))
	for index, row := range rows {
		styled[index] = askUnstyledList(row...)
	}
	return styled
}

// Text shows as it is: each character that could start inline syntax is
// escaped, wherever it stands (escapeMarkdownProse in
// frontend/src/lib/quoteUtils.ts).
func TestAskMarkdownTextEscapesInlineSyntax(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `a \* b \_c\_ \[x\](y) \<b\> \&amp; \| \~ \`+"`"+` \\ ! ( ) # + - . =`,
		askMarkdownText(`a * b _c_ [x](y) <b> &amp; | ~ `+"`"+` \ ! ( ) # + - . =`))
	assert.Empty(t, askMarkdownText(""))
}

// A marker at the start of a line that would start a block takes a backslash
// before its last character: an ATX heading, a list item, a setext underline
// or a thematic break. A line indented by four spaces or more starts no
// block inside a paragraph, and a marker that no space follows starts none.
func TestAskMarkdownTextEscapesBlockMarkers(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"# Title":                 `\# Title`,
		"## Title":                `#\# Title`,
		"###### Six":              `#####\# Six`,
		"####### Seven":           "####### Seven",
		"#hashtag":                "#hashtag",
		"#":                       `\#`,
		"#\u00a0Title":            "\\#\u00a0Title",
		"- item":                  `\- item`,
		"+ item":                  `\+ item`,
		"-":                       `\-`,
		"=":                       `\=`,
		"---":                     `--\-`,
		"===  ":                   `==\=  `,
		"-- x":                    "-- x",
		"-x":                      "-x",
		"1. one":                  `1\. one`,
		"12) twelve":              `12\) twelve`,
		"123456789. nine digits":  `123456789\. nine digits`,
		"1234567890. ten digits":  "1234567890. ten digits",
		"1.5 litres":              "1.5 litres",
		"   # three spaces":       `   \# three spaces`,
		"    # four spaces":       "    # four spaces",
		"> quote":                 `\> quote`,
		"* star":                  `\* star`,
		"Tests pass.":             "Tests pass.",
		"https://example.com/a_b": `https://example.com/a\_b`,
	} {
		assert.Equal(t, want, askMarkdownText(text), text)
	}
}

// Each line break is a hard break, and each line is escaped on its own, since
// a list item or a heading can interrupt a paragraph.
func TestAskMarkdownTextKeepsLineBreaks(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "First line\\\n\\- not an item\\\n\\# not a heading", askMarkdownText("First line\n- not an item\n# not a heading"))
	assert.Equal(t, "a\\\n\\\nb", askMarkdownText("a\n\nb"), "an empty line shows")
	assert.Equal(t, "a\\\\\\\nb", askMarkdownText("a\\\nb"), "a backslash at the end of a line stays a backslash")
}

// A list is a Markdown list of the escaped items, and a line break inside an
// item is a hard break that the item's indent continues.
func TestAskMarkdownList(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "- One\n- \\*Two\\*\n- 1\\. Three", askMarkdownList(askUnstyledList("One", "*Two*", "1. Three"), false))
	assert.Equal(t, "1. One\\\n   two\n2. \\- Three", askMarkdownList(askUnstyledList("One\ntwo", "- Three"), true))
	items := make([]askStyledText, 10)
	for index := range items {
		items[index] = askUnstyled("x\ny")
	}
	list := askMarkdownList(items, true)
	assert.Contains(t, list, "\n10. x\\\n    y", "a wider number indents its continuation further")
	assert.Empty(t, askMarkdownList(nil, false))
}

// A table is a GFM table. Its header is its first row when the table states
// header rows, else a row of empty cells, since a GFM table needs one. Each
// row has as many cells as the widest row, and a cell shows on one line with
// its pipes escaped.
func TestAskMarkdownTable(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "| Area | Owner |\n| --- | --- |\n| Speed | Ana |\n| Size \\| weight |  |",
		askMarkdownTable(askUnstyledRows([]string{"Area", "Owner"}, []string{"Speed", "Ana"}, []string{"Size | weight"}), 1))
	assert.Equal(t, "|  |  |\n| --- | --- |\n| A | B |\n| one two | \\*C\\* |",
		askMarkdownTable(askUnstyledRows([]string{"A", "B"}, []string{"one\ntwo", "*C*"}), 0))
	assert.Equal(t, "| H1 |\n| --- |\n| H2 |\n| D |",
		askMarkdownTable(askUnstyledRows([]string{"H1"}, []string{"H2"}, []string{"D"}), 2), "a second header row shows as a row of the body")
	assert.Equal(t, "|  |\n| --- |\n| A |", askMarkdownTable(askUnstyledRows(nil, []string{"A"}, nil), 0), "rows of no cell add nothing")
	assert.Empty(t, askMarkdownTable(askUnstyledRows(nil, nil), 0))
}

// The fence of a code block is longer than any run of backticks in its
// source, so no line of the source ends it.
func TestAskCodeBlockFenceOutgrowsTheSource(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "```mermaid\ngraph TD\n```", askCodeBlock("mermaid", "graph TD"))
	assert.Equal(t, "```\na `b` c\n```", askCodeBlock("", "a `b` c"))
	assert.Equal(t, "````mermaid\n```\nb\n````", askCodeBlock("mermaid", "```\nb"))
	assert.Equal(t, "``````\na `````\n``````", askCodeBlock("", "a `````"))
	assert.Equal(t, "```mermaid\n\n```", askCodeBlock("mermaid", ""))
}

// The context of a field is Markdown in the questions and in the form alike:
// its text shows as it is, with its line breaks, and its <pre> block, its
// list and its table show as Markdown blocks.
func TestAskContextIsMarkdownInBothViews(t *testing.T) {
	t.Parallel()
	context := `<p>Sessions *live* in memory &amp; are lost.<br>- not a list</p>` +
		"<pre>raw\n  code</pre>" +
		`<ul><li>One</li><li>Two_b</li></ul>` +
		`<table><thead><tr><th>Store</th><th>Cost</th></tr></thead><tr><td>SQLite</td><td>0 | free</td></tr></table>`
	want := "Sessions \\*live\\* in memory \\& are lost.\\\n\\- not a list" +
		"\n\n```\nraw\n  code\n```" +
		"\n\n- One\n- Two\\_b" +
		"\n\n| Store | Cost |\n| --- | --- |\n| SQLite | 0 \\| free |"

	questions := readOmpQuestions(t, ompForm(`<form>`+context+`<fieldset><legend>Session store</legend>`+
		`<label><input type=radio name=store value=sqlite>SQLite</label><label><input type=radio name=store value=redis>Redis</label></fieldset></form>`))
	require.Len(t, questions, 1)
	assert.Equal(t, want, questions[0].GetContext())

	elicitation := readOmpPrompt(t, ompForm(`<form>`+context+`<label>Note <input name=note></label></form>`), nil).GetElicitation()
	require.NotNil(t, elicitation)
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(elicitation.GetSchemaJson()), &schema))
	assert.Equal(t, want, schema.Properties["field1"].Description)
}

// askChoiceContext is the context that the question of a form of one radio
// group states, with the markup before the group.
func askChoiceContext(t *testing.T, markup string) string {
	t.Helper()
	questions := readOmpQuestions(t, ompForm(`<form>`+markup+`<fieldset><legend>Store</legend>`+
		`<label><input type=radio name=store value=a>A</label><label><input type=radio name=store value=b>B</label></fieldset></form>`))
	require.Len(t, questions, 1)
	return questions[0].GetContext()
}

// The styles of the text show as Markdown: bold, italic and code spans. A
// styled run never starts or ends at white space, nested styles nest, a code
// span outgrows the backticks inside it, and escaped text keeps its escapes
// inside a style.
func TestAskMarkdownWritesTheStylesOfText(t *testing.T) {
	t.Parallel()
	for markup, want := range map[string]string{
		`<p>Use <b>bold</b>, <i>italic</i> and <code>code</code>.</p>`:                  "Use **bold**, *italic* and `code`.",
		`<p>Use <strong>strong</strong>, <em>em</em>, <kbd>Ctrl</kbd>.</p>`:             "Use **strong**, *em*, `Ctrl`.",
		`<p>A<strong> spaced </strong>word</p>`:                                         "A **spaced** word",
		`<p>a<b> </b>b</p>`:                                                             "a b",
		`<p><b>bold <i>both</i> bold</b></p>`:                                           "**bold *both* bold**",
		`<p><i>a<b>b</b></i></p>`:                                                       "*a**b***",
		`<p><b><i>x</i></b><i>y</i></p>`:                                                "***x**y*",
		`<p><b>see <code>x</code></b></p>`:                                              "**see `x`**",
		"<p>Run <code>a`b</code> and <code>`x`</code></p>":                              "Run ``a`b`` and `` `x` ``",
		`<p><b>a_b *c*</b></p>`:                                                         `**a\_b \*c\***`,
		`<p>x<b>"y"</b>z</p>`:                                                           `x"y"z`,
		`<p><b>one<br>two</b></p>`:                                                      "**one**\\\n**two**",
		`<p>- <b>x</b></p>`:                                                             `\- **x**`,
		`<ul><li><b>One</b> first</li><li>Two</li></ul>`:                                "- **One** first\n- Two",
		`<table><tr><th>A</th></tr><tr><td><code>a|b</code> <i>c</i></td></tr></table>`: "| A |\n| --- |\n| `a\\|b` *c* |",
	} {
		assert.Equal(t, want, askChoiceContext(t, markup), markup)
	}
}

// The title of a section keeps its styles in the context, while the question
// that the reader compares is plain text.
func TestAskMarkdownWritesTheStylesOfATitle(t *testing.T) {
	t.Parallel()
	questions := readOmpQuestions(t, ompForm(`<form><fieldset><legend>Pick <b>one</b></legend><p>Store</p>`+
		`<label><input type=radio name=store value=a>A</label><label><input type=radio name=store value=b>B</label></fieldset></form>`))
	require.Len(t, questions, 1)
	assert.Equal(t, "Store", questions[0].GetQuestion())
	assert.Equal(t, "Pick **one**", questions[0].GetContext())
}
