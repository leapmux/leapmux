import { describe, expect, it } from 'vitest'
import { dropNeedlessEscapes, writeAsTyped } from './markdownEscapes'

describe('writeAsTyped', () => {
  it.each([
    ['an index', 'arr\\[0] = 1', 'arr[0] = 1'],
    ['a type argument', 'Vec\\<T> and Map\\<K, V>', 'Vec<T> and Map<K, V>'],
    ['an unknown tag', '\\<script>x\\</script>', '<script>x</script>'],
    ['a tag without its partner', 'wrap it in a \\<div>', 'wrap it in a <div>'],
    ['a glob', 'src/\\*\\*/\\*.ts and \\*.js', 'src/**/*.ts and *.js'],
    ['home paths', 'cp \\~/a \\~/b', 'cp ~/a ~/b'],
    ['an issue number', '\\#5 fix', '#5 fix'],
    ['a flag', '\\--flag', '--flag'],
    ['an equals sign', '\\=== a', '=== a'],
    ['a pipe', '\\| a | b |', '| a | b |'],
    ['a checkbox', '\\[x] done', '[x] done'],
    ['an underscore at a word edge', '\\_foo and bar\\_', '_foo and bar_'],
    ['an identifier', 'COMMANDCODE\\_MODE\\_CONTEXT', 'COMMANDCODE_MODE_CONTEXT'],
    ['a file name', 'blank-new\\.txt', 'blank-new.txt'],
    ['a URL', 'http\\://localhost:5173/a\\_b', 'http://localhost:5173/a_b'],
    ['an autolink', 'see <http://a.b/c>', 'see http://a.b/c'],
    ['an autolink of an address', 'see <ops@x.test>', 'see ops@x.test'],
    // Without the brackets, Markdown makes no link of it.
    ['an autolink with another protocol', 'see <ftp://a.b/c>', 'see <ftp://a.b/c>'],
    ['an address', 'ops\\@example.com', 'ops@example.com'],
    ['a leading space', '&#x20;a', ' a'],
    ['arguments', 'fn(\\*args, \\*\\*kwargs)', 'fn(*args, **kwargs)'],
    ['a multiplication', 'a \\* b \\* c', 'a * b * c'],
    ['a line of equals signs after a blank line', 'a\n\n\\===', 'a\n\n==='],
    ['several blocks', '- arr\\[0]\n\n> x\\_\n\n## \\#5', '- arr[0]\n\n> x_\n\n## #5'],
    ['a table cell', '| a\\_ |\n| --- |\n| \\~/b |', '| a_ |\n| --- |\n| ~/b |'],
  ])('removes the escape of %s', (_name, markdown, expected) => {
    expect(writeAsTyped(markdown)).toBe(expected)
  })

  it.each([
    ['a word', 'find . -name \\*test\\*', 'find . -name *test*'],
    ['a dunder name', '\\_\\_init\\_\\_.py', '__init__.py'],
    ['paths after a colon', '-v \\~/a:\\~/b', '-v ~/a:~/b'],
    ['an image', '\\![a](b)', '![a](b)'],
    ['a format before a letter', '**a(b)**&#x63; d', '**a(b)**c d'],
    ['a glob list', 'src/\\*.ts,\\*.js', 'src/*.ts,*.js'],
  ])('sends the delimiters around %s as typed', (_name, markdown, expected) => {
    expect(writeAsTyped(markdown)).toBe(expected)
  })

  it.each([
    ['a heading', '\\# a'],
    ['a list', '\\- a'],
    ['a list with an asterisk', '\\* a'],
    ['an ordered list', '1\\. a'],
    ['a quote', '\\> a'],
    ['a divider', '\\*\\*\\*'],
    ['a link', '\\[a](b)'],
    ['a character reference', '\\&amp;'],
    ['a rendered tag', '\\<b>x\\</b>'],
    ['a line break tag', 'a\\<br>b'],
    ['a heading underline', 'a\n\\==='],
    ['an indented code block', '&#x9;a'],
  ])('keeps an escape that prevents %s', (_name, markdown) => {
    const kept = writeAsTyped(markdown)
    expect(kept).toMatch(/\\|&#x/)
    expect(writeAsTyped(kept)).toBe(kept)
  })

  it('keeps the escape of a backtick that starts code', () => {
    expect(writeAsTyped('\\`x\\` y')).toBe('\\`x` y')
  })

  it('keeps the escape of a name that a definition of another block defines', () => {
    const markdown = '\\[a] b\n\n[a]: http://x.test'
    expect(writeAsTyped(markdown)).toBe(markdown)
  })

  it('leaves code alone', () => {
    const markdown = '`a\\_b` and\n\n```\nc\\_d &#x20;\n```'
    expect(writeAsTyped(markdown)).toBe(markdown)
    expect(writeAsTyped(`x\\_ ${markdown}`)).toBe(`x_ ${markdown}`)
  })

  it.each([
    ['C:\\\\new', 'a path', 'C:\\new'],
    ['a\\\\\\*b', 'a backslash before an asterisk', 'a\\*b'],
    ['s/\\\\(a\\\\)/', 'a backslash before a bracket', 's/\\(a\\)/'],
    ['\\\\\\[a]\\(b)', 'a backslash before a link', '\\[a](b)'],
  ])('writes %s for %s', (markdown, _name, expected) => {
    expect(writeAsTyped(markdown)).toBe(expected)
  })

  it('keeps formatting that the user made', () => {
    expect(writeAsTyped('*a*\\*b')).toBe('*a*\\*b')
    expect(writeAsTyped('**a** and \\*b')).toBe('**a** and *b')
  })

  it('returns a text without escapes as it is', () => {
    expect(writeAsTyped('')).toBe('')
    expect(writeAsTyped('plain *text* `code`')).toBe('plain *text* `code`')
  })

  it('preserves escapes inside leapmux: mention link labels', () => {
    const mention = '[\\[WIP\\] \\*all\\*](leapmux:agent/ag_1,worker=wk_1)'
    expect(writeAsTyped(`check ${mention} and arr\\[0]`)).toBe(`check ${mention} and arr[0]`)
  })

  it('stays fast and correct for a block with very many necessary escapes', () => {
    const line = '\\[a](b) and \\[c](d) in arr\\[0]'
    const result = writeAsTyped(Array.from({ length: 200 }).fill(line).join('\n'))
    expect(result.match(/\\\[a\]\(b\)/g)).toHaveLength(200)
  })
})

describe('dropNeedlessEscapes', () => {
  it.each([
    ['arr\\[0] and Vec\\<T>', 'arr[0] and Vec<T>'],
    ['cp \\~/a \\~/b', 'cp ~/a ~/b'],
    ['\\~a~ and 3\\~5, 10\\~15', '~a~ and 3~5, 10~15'],
    ['src/\\*\\*/\\*.ts', 'src/**/*.ts'],
    ['a \\* b', 'a * b'],
    ['http\\://a.b/c', 'http://a.b/c'],
  ])('shortens %s', (markdown, expected) => {
    expect(dropNeedlessEscapes(markdown)).toBe(expected)
  })

  it.each([
    ['literal stars', '\\*literal stars*'],
    ['a literal underscore pair', '\\_a_'],
    ['a literal strikethrough', '\\~~a~~'],
    ['an image', '\\![a](b)'],
    ['a backslash', 'a\\\\(b'],
  ])('keeps the escape of %s, because nobody typed it', (_name, markdown) => {
    expect(dropNeedlessEscapes(markdown)).toBe(markdown)
  })

  it.each([
    ['emphasis after a letter', '&#x58;_em_'],
    ['bold after a letter', '&#x58;__b__'],
    ['emphasis before a letter', '_em_&#x58;'],
    ['bold before a letter', '__b__&#x58;'],
  ])('keeps character reference for %s in writeAsTyped so intraword underscore formatting survives', (_name, markdown) => {
    expect(writeAsTyped(markdown)).toBe(markdown)
  })
})
