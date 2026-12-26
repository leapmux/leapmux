package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The context of an Oh My Pi question, as the Worker writes it, reads as
// plain text: no escapes, its line breaks, a list as a list, a table as
// aligned columns, and a code block and a Mermaid diagram as fenced source.
func TestMarkdownPlainText_TheContextOfAForm(t *testing.T) {
	t.Parallel()
	context := "Sessions \\*live\\* in memory \\& are **kept** in ``a`b`` files.\\\n\\- not a list" +
		"\n\n```\nraw\n  code\n```" +
		"\n\n- One\n- Two\\_b" +
		"\n\n| Store | Cost |\n| --- | --- |\n| SQLite | 0 \\| free |\n| `Redis` | *more* |" +
		"\n\n```mermaid\nflowchart LR\n  Gateway --> Billing\n```"
	assert.Equal(t, "Sessions *live* in memory & are kept in a`b files.\n- not a list"+
		"\n\n```\nraw\n  code\n```"+
		"\n\n- One\n- Two_b"+
		"\n\nStore   Cost\n------  --------\nSQLite  0 | free\nRedis   more"+
		"\n\n```mermaid\nflowchart LR\n  Gateway --> Billing\n```",
		markdownPlainText(context))
}

func TestRequestTablesUseDisplayColumns(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"A     B", "中文  C", "e\u0301     D"}, formatRows("", [][]string{{"A", "B"}, {"中文", "C"}, {"e\u0301", "D"}}))
	assert.Equal(t, "A     B\n----  -\n中文  C\ne\u0301     D", markdownPlainText("| A | B |\n| --- | --- |\n| 中文 | C |\n| e\u0301 | D |"))
}

func TestMarkdownPlainText(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ markdown, want string }{
		"empty":                                              {"", ""},
		"styles":                                             {"Use **bold**, *italic*, ~~gone~~ and `code`.", "Use bold, italic, gone and code."},
		"single tildes":                                      {"3~5분, 약 10~15분 in ~/a:~/b and ~word~, not ~~gone~~", "3~5분, 약 10~15분 in ~/a:~/b and ~word~, not gone"},
		"two tildes, then one":                               {"~~a~ b", "~~a~ b"},
		"one tilde, then two":                                {"~a~~ b", "~a~~ b"},
		"three tildes":                                       {"a ~~~b~~~", "a ~~~b~~~"},
		"Korean after a sign":                                {"**굵게(bold)**은 *강조(x)*는 ~~취소(x)~~는 **\"인용\"**이라고", "굵게(bold)은 강조(x)는 취소(x)는 \"인용\"이라고"},
		"Korean before a sign":                               {"이것은**(중요)**합니다, 이것은~~(취소)~~합니다", "이것은(중요)합니다, 이것은(취소)합니다"},
		"Japanese after a sign":                              {"**この文。**次の **「引用」**です", "この文。次の 「引用」です"},
		"Chinese after a sign":                               {"**“注意”**这一点，请看**《手册》**第一章", "“注意”这一点，请看《手册》第一章"},
		"Korean after an emoji":                              {"**완료 ✅**입니다 **완료 🎉**입니다", "완료 ✅입니다 완료 🎉입니다"},
		"Korean in a cell":                                   {"| A |\n| --- |\n| **굵게(b)**은 |", "A\n---------\n굵게(b)은"},
		"Korean after nested formats":                        {"***둘 다(x)***는 ~~**굵게(b)**~~는", "둘 다(x)는 굵게(b)는"},
		"Korean after code and a link":                       {"**`코드`**를 **[문서](https://x.y)**의", "코드를 문서 (https://x.y)의"},
		"Korean on several lines":                            {"**굵게\n(b)**은\n**(c)**도", "굵게\n(b)은\n(c)도"},
		"Korean in a list and a quote":                       {"- **(b)**은\n\n> ~~(c)~~는", "- (b)은\n\n> (c)는"},
		"Korean after an underscore":                         {"_강조(x)_는 __굵게(b)__은", "_강조(x)_는 __굵게(b)__은"},
		"Korean and signs that stay":                         {"**굵게(b)은, 가 **** 나, 가 ~~~~ 나", "**굵게(b)은, 가 **** 나, 가 ~~~~ 나"},
		"a Latin letter after a sign":                        {"**a)**b ~~a)~~b **done ✅**b", "**a)**b ~~a)~~b **done ✅**b"},
		"Korean operators and escapes":                       {"가 * 나 * 다, 이름_값_x, \\*\\*굵게(b)\\*\\*은", "가 * 나 * 다, 이름_값_x, **굵게(b)**은"},
		"escapes and entities":                               {`a &amp; b \&amp; c &#x41; \\ \*`, `a & b &amp; c A \ *`},
		"soft and hard line breaks":                          {"one\ntwo\\\nthree  \nfour", "one\ntwo\nthree\nfour"},
		"a heading and a rule":                               {"# Title\n\nText\n\n---\n\nMore", "Title\n\nText\n\n----\n\nMore"},
		"links":                                              {"[docs](https://example.com/docs), <https://example.com> and [https://x.y](https://x.y)", "docs (https://example.com/docs), https://example.com and https://x.y"},
		"an image":                                           {"![a chart](chart.png)", "a chart (chart.png)"},
		"an ordered list":                                    {"3. One\\\n   two\n4. Three", "3. One\n   two\n4. Three"},
		"a nested list":                                      {"- a\n  - b\n  - c\n- d", "- a\n  - b\n  - c\n- d"},
		"a loose list":                                       {"- a\n\n  more\n\n- b", "- a\n\n  more\n\n- b"},
		"a quote":                                            {"> quoted\n> text", "> quoted\n> text"},
		"a fence of backticks":                               {"````\n```\nx\n````", "````\n```\nx\n````"},
		"an indented code block":                             {"Text\n\n    indented\n    code", "Text\n\n```\nindented\ncode\n```"},
		"a table of no header":                               {"|  |  |\n| --- | --- |\n| A | B |", "A  B"},
		"a table cell of raw HTML":                           {"| A |\n| --- |\n| one<br>two |", "A\n----------\none<br>two"},
		"raw HTML":                                           {"<div>\nblock\n</div>\n\ntext <b>bold</b>", "<div>\nblock\n</div>\n\ntext <b>bold</b>"},
		"a code span of a line break":                        {"`a\nb`", "a b"},
		"text that only looks escaped":                       {"C:\\path\\to", "C:\\path\\to"},
		"a paragraph after a list item":                      {"1. one\n\ntext", "1. one\n\ntext"},
		"a paragraph after two items":                        {"- a\n- b\n\ntext", "- a\n- b\n\ntext"},
		"a heading after two items":                          {"1. a\n2. b\n# Title", "1. a\n2. b\n\nTitle"},
		"a table of a header alone":                          {"| A | B |\n| --- | --- |", "A  B\n-  -"},
		"a table of uneven rows":                             {"| A | B |\n| --- | --- |\n| 1 |\n| 2 | 3 | 4 |", "A  B\n-  -\n1\n2  3"},
		"a pipe in the code of a cell":                       {"| A |\n| --- |\n| `x \\| y` |", "A\n-----\nx | y"},
		"an entity in a link address":                        {"[a](https://x.y/?b&amp;c)", "a (https://x.y/?b&c)"},
		"an email address as a link":                         {"<a@b.co>", "a@b.co"},
		"an escape in a fence language":                      {"~~~a\\*b\nx\n~~~", "```a*b\nx\n```"},
		"a variation selector of a quote before a sign":      {"\u201c\ufe01**(b)**은", "\u201c\ufe01(b)은"},
		"a variation selector of an ideograph before a sign": {"葛\U000e0100**(b)**은", "葛\U000e0100(b)은"},
		"a variation selector at the start":                  {"\ufe00**b**", "\ufe00b"},
	} {
		assert.Equal(t, tc.want, markdownPlainText(tc.markdown), name)
	}
}
