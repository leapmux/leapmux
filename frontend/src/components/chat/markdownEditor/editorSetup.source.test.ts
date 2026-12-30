import type { EditorView } from '@milkdown/prose/view'
import type { TestComposer } from '~/test-support/composerEditor'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { markdownSourceKey } from '@milkdown/core'
import { describe, expect, it } from 'vitest'
import { makeComposer } from '~/test-support/composerEditor'

/**
 * An editor that keeps its source, as the forms of the memory use it. A text goes in, and only what the user edits comes
 * out in another form.
 */

const REPOSITORY = join(import.meta.dirname, '../../../../..')

const FORMS: Record<string, string> = {
  'a paragraph': 'One line.',
  'a paragraph with a line ending': 'One line.\n',
  'the spaces and the empty lines around a text': '\n\n  a\n\n\n\nb  \n\n',
  'a heading directly before a text': '# T\ntext\n## U\nmore',
  'an underlined heading': 'Title\n=====\n\ntext\n\nPart\n---\nmore\n',
  'a front matter': '---\ntitle: x\n---\n\n# A\ntext\n',
  'a table': 'a\n\n| a | long name |\n|---|:-:|\n| 1 | 2 |\n\nb\n',
  'a nested list with four spaces': '- a\n    - b\n        - c\n- d\n\nend\n',
  'an ordered list with one number': '1. a\n1. b\n1. c\n\nend\n',
  'an ordered list that starts later': '3) a\n4) b\n\nend\n',
  'lists in a row': '- a\n\n* b\n\n+ c\n\n1. x\n1. y\n\n1) z\n',
  'a loose list': '- a\n\n- b\n\n  more\n- c\n',
  'a list of tasks': '* [ ] a\n* [x] b\n\nend\n',
  'code between tildes': '~~~js\nx\n~~~\n\nend\n',
  'indented code': 'a\n\n    code\n      more\n\nend\n',
  'only indented code': '    npm run build\n    npm test\n',
  'indented code with a tab after empty lines': '\n \n\tnpm test\n',
  'code with a long fence': '````md\n```\nx\n```\n````\nend\n',
  'the definitions of links': '[a][1], [b], and ![c][1]\n\n[1]: http://x.test "T"\n[b]: <docs/b c.md>\n\nlast\n',
  'a definition at the start': '[1]: http://x.test\n\n[a][1]\n\nlast\n',
  'one paragraph and a definition': 'one\n\n[a]: http://x.test\n',
  'one paragraph after definitions': '\n[a]: http://x.test\n[b]: http://y.test\n\nend\n\n',
  'one paragraph between definitions': '[a]: http://x.test\n\nsee [a]\n\n[b]: http://y.test\n[a b]: <c d> "T"',
  'definitions around each paragraph': '[a]: http://a.test\n\none [a]\n\n[b]: http://b.test\n\ntwo [b]\n\n[c]: http://c.test\n',
  'a footnote': 'a[^1]\n\n[^1]: note\n\nb\n',
  'a footnote beside other forms': '# Staging\nThe Hub runs on port 4327[^1].\n\n* one\n* two\n    * three\n\nPart\n----\n|a|b|\n|--|--|\n|1|2 & 3|\n\nSee [the guide][g].\n\n[g]: https://docs.test/guide\n[unused]: https://docs.test/other\n\n[^1]: Ask for the password.\n',
  'a tag that ends in another block': 'a <b>x\n\n* y\n    * z\n\nc</b> d\n===\n\n[unused]: http://x.test\n',
  'a folded part': '# A\n<details>\n<summary>Ports</summary>\n\n* 1\n    * 2\n\n</details>\n\nSee [x][1].\n\n[1]: http://x.test\n[unused]: http://y.test\n',
  'links with their own path': 'see [a.md](a.md), <http://x.test>, http://x.test/a_b, and <ftp://x.test>\n\nend\n',
  'HTML': '<!-- c -->\n\ntext <br/> more\n\n<details>\n<summary>S</summary>\n\nbody\n\n</details>\n\n<div>\nx\n</div>\n',
  'line break tags': 'one<br />two\n\n| a<br />b | c |\n|---|---|\n| d | <br /> |\n\n- **x<br />y**\n\n# a<br />b\n',
  'HTML with empty lines': '<!-- a\n\n  b\n\n\n* c -->\n\n<script>\na[0]\n\nb\n</script>\n\n> <!-- d\n>\n> e -->\n\n- f\n\n  <!-- g\n\n  h -->\n- i\n',
  'an empty paragraph as HTML': 'a\n\n<br />\n\nb\n',
  'dividers': 'a\n\n***\n\nb\n\n- - -\n\nc\n',
  'needless and necessary escapes': 'a\\_b and arr\\[0]\n\n\\# no heading\n\n1\\. no list\n',
  'emphasis with both signs': '*a* _b_ **c** __d__ ***e***\n\nend\n',
  'hard breaks': 'a  \nb\\\nc\n\nend\n',
  'lines in a paragraph': 'one\ntwo\nthree\n\nend\n',
  'Korean': '# 규칙\n커밋 메시지는 **명령문(영어)**으로 쓴다.\n\n\n- 테스트를 먼저 쓴다\n    - [가이드.md](가이드.md)를 읽는다\n\n표\n===\n| 이름 | 값 |\n|--|--|\n| 가 | 1 |\n',
  'line endings of Windows': '# A\r\ntext\r\n\r\n* a\r\n    * b\r\n\r\n```\r\nx\r\ny\r\n```\r\nend\r\n',
  'a byte order mark': '\uFEFF# A\n\ntext\n',
}

const DOCUMENTS = ['AGENTS.md', 'CONTRIBUTING.md'].map(name => [name, readFileSync(join(REPOSITORY, name), 'utf8')] as const)

function sourceOf(view: EditorView) {
  return markdownSourceKey.getState(view.state)!.current!
}

/** The position of a top-level block. The number of the blocks gives the end of the document. */
function startOf(view: EditorView, block: number): number {
  let start = 0
  for (let index = 0; index < block; index++)
    start += view.state.doc.child(index).nodeSize
  return start
}

/** Type a character into the first text of a top-level block. A block without a text, such as a divider, gives false. */
function typeInto(view: EditorView, block: number): boolean {
  const start = startOf(view, block)
  let at: number | undefined
  view.state.doc.child(block).descendants((node, position) => {
    if (at === undefined && node.isText)
      at = start + 1 + position + 1
    return at === undefined
  })
  if (at === undefined)
    return false
  view.dispatch(view.state.tr.insertText('X', at))
  return true
}

/** Edit each `step`th block alone, and return how many of them had a text. */
function editEachBlock({ view, saved }: TestComposer, text: string, step = 1): number {
  const loaded = view.state
  const blocks = sourceOf(view).blocks!
  expect(blocks).not.toContain(null)
  let edited = 0
  for (let index = 0; index < blocks.length; index += step) {
    view.updateState(loaded)
    if (!typeInto(view, index))
      continue
    edited++
    const { from, to } = blocks[index]!
    const result = saved()
    expect(result.slice(0, from)).toBe(text.slice(0, from))
    expect(result.slice(result.length - (text.length - to))).toBe(text.slice(to))
    const block = result.slice(from, result.length - (text.length - to))
    expect(block).toContain('X')
    expect(block).not.toBe(text.slice(from, to))
  }
  view.updateState(loaded)
  return edited
}

describe('an editor that keeps its source', () => {
  it.each<readonly [string, string]>([...Object.entries(FORMS), ...DOCUMENTS, ['no text', ''], ['only empty lines', '\n \n']])('gives %s back without an edit', async (_name, text) => {
    const { view, saved } = await makeComposer(text, true)
    expect(saved()).toBe(text)
    // The focus and a new selection are no edit.
    view.dispatch(view.state.tr.setMeta('any', true))
    expect(saved()).toBe(text)
  })

  it.each(Object.entries(FORMS))('changes only the edited block of %s', async (_name, text) => {
    expect(editEachBlock(await makeComposer(text, true), text)).toBeGreaterThan(0)
  })

  it.each(DOCUMENTS)('changes only the edited block of %s', async (name, text) => {
    // Each edit reads the whole document again, so a long one takes only some of its blocks.
    const step = name === 'CONTRIBUTING.md'
      ? 20
      : 1
    expect(editEachBlock(await makeComposer(text, true), text, step)).toBeGreaterThan(10)
  })

  /** The text after `edit`, which gets the editor with `text`. */
  async function after(text: string, edit: (view: EditorView) => void): Promise<string> {
    const { view, saved } = await makeComposer(text, true)
    edit(view)
    return saved()
  }
  const remove = (from: number, count = 1) => (view: EditorView) => {
    view.dispatch(view.state.tr.delete(startOf(view, from), startOf(view, from + count)))
  }
  const insert = (at: number, ...blocks: string[]) => (view: EditorView) => {
    const { paragraph } = view.state.schema.nodes
    view.dispatch(view.state.tr.insert(startOf(view, at), blocks.map(text => paragraph!.create(null, text === ''
      ? null
      : view.state.schema.text(text)))))
  }

  describe('beside a block that reads as nothing or has no form', () => {
    /** Delete the text of a paragraph, as a selection and Backspace do. */
    const empty = (block: number) => (view: EditorView) => {
      const start = startOf(view, block) + 1
      view.dispatch(view.state.tr.delete(start, start + view.state.doc.child(block).content.size))
    }
    const type = (block: number, text = 'X') => (view: EditorView) => view.dispatch(view.state.tr.insertText(text, startOf(view, block) + 1))
    /** Turn a heading into a paragraph. */
    const unhead = (block: number) => (view: EditorView) => view.dispatch(view.state.tr.setNodeMarkup(startOf(view, block), view.state.schema.nodes.paragraph))
    const both = (...edits: ((view: EditorView) => void)[]) => (view: EditorView) => edits.forEach(edit => edit(view))

    it.each<[string, string, (view: EditorView) => void, string]>([
      ['an indented code behind a list and an emptied paragraph', '* a\n* b\n\ntext\n\n    npm test\n\nend', empty(1), '* a\n* b\n\n\n```\nnpm test\n```\n\nend'],
      ['an indented code behind a footnote and an emptied paragraph', 'x[^1]\n\n[^1]: note\n\ntext\n\n    npm test\n\nend', empty(2), 'x[^1]\n\n[^1]: note\n\n\n```\nnpm test\n```\n\nend'],
      [
        'two paragraphs behind an HTML block with a typed character',
        '<p align="center">\nSee [the guide][g].\n</p>\n\n# T\ntext\n\n[g]: http://x.test',
        both(unhead(1), type(0)),
        'X<p align="center">\nSee [the guide][g].\n</p>\n\nT\n\ntext\n\n[g]: http://x.test',
      ],
      [
        'two lists behind an HTML block with a typed character',
        '<br />\n[a][1]\n\n* b\n\ntext\n\n* c\n    * d\n\n[1]: http://x.test\n',
        both(remove(2), type(0)),
        'X<br />\n[a][1]\n\n* b\n\n- c\n  * d\n\n[1]: http://x.test\n',
      ],
    ])('keeps apart %s', async (_name, text, edit, expected) => {
      expect(await after(text, edit)).toBe(expected)
    })

    it('still escapes what the user types behind it', async () => {
      const text = '<p align="center">\nSee [the guide][g].\n</p>\n\narr\n\n[g]: http://x.test\n[1]: http://y.test'
      expect(await after(text, both(type(0), type(1, '[1] ')))).toBe('X<p align="center">\nSee [the guide][g].\n</p>\n\n\\[1] arr\n\n[g]: http://x.test\n[1]: http://y.test')
    })
  })

  describe('with a definition inside of a block', () => {
    // The editor writes the address into each link of an edited block, and it has no node for the definition.
    const text = '> [q][1]\n>\n> [1]: http://x.test\n\nuse [q][1]\n\n* last\n'

    it.each<[string, (view: EditorView) => void, string]>([
      ['of another block', view => typeInto(view, 1), '> [q][1]\n>\n> [1]: http://x.test\n\nuXse [q](http://x.test)\n\n* last\n'],
      ['of the edited block', view => typeInto(view, 0), '> [q](http://x.test)X\n\n[1]: http://x.test\n\nuse [q][1]\n\n* last\n'],
      ['of a deleted block', remove(0), '[1]: http://x.test\n\nuse [q][1]\n\n* last\n'],
      ['of an emptied block', view => view.dispatch(view.state.tr.delete(2, 3)), '\n[1]: http://x.test\n\nuse [q][1]\n\n* last\n'],
    ])('keeps the definition %s, and the links to it', async (_name, edit, expected) => {
      expect(await after(text, edit)).toBe(expected)
    })

    it('keeps it before a definition with the same name, which Markdown ignores', async () => {
      expect(await after('- a\n\n  [1]: http://x.test\n  [b c]: <d e>\n    "T"\n\n[1]: http://y.test\n\nuse [q][1]\n', view => typeInto(view, 0)))
        .toBe('- aX\n\n[1]: http://x.test\n[b c]: <d e> "T"\n\n[1]: http://y.test\n\nuse [q][1]\n')
    })

    it('keeps it with the line endings of the text', async () => {
      expect(await after(`\uFEFF${text}`.replaceAll('\n', '\r\n'), remove(0))).toBe('\uFEFF[1]: http://x.test\r\n\r\nuse [q][1]\r\n\r\n* last\r\n')
    })
  })

  const FOLDED = FORMS['a folded part']!
  const NOTED = FORMS['a footnote beside other forms']!
  /** Type a character at the end of a paragraph, also behind a tag. */
  const typeBehind = (block: number) => (view: EditorView) =>
    view.dispatch(view.state.tr.insertText('X', startOf(view, block + 1) - 1))

  it.each<[string, string, (view: EditorView) => void, string, string]>([
    ['types behind a start tag', FOLDED, typeBehind(1), '</summary>', '</summary>X'],
    ['types behind an end tag', FOLDED, typeBehind(3), '</details>', '</details>X'],
    ['removes an end tag', FOLDED, remove(3), '</details>\n\n', ''],
    ['removes a start tag', FOLDED, remove(1), '<details>\n<summary>Ports</summary>\n\n', '\n'],
    ['removes a footnote', NOTED, remove(6), '\n\n[^1]: Ask for the password.\n', '\n'],
    ['removes the reference to a footnote', NOTED, remove(1), 'The Hub runs on port 4327[^1].\n\n', '\n'],
  ])('keeps each other block when the user %s', async (_name, text, edit, from, to) => {
    expect(await after(text, edit)).toBe(text.replace(from, to))
  })

  it.each([
    ['[a][1] b\n\n[1]: http://x.test\n\nlast\n', 1, '[a][1] b\n\n[1]: http://x.test\n\narr\\[1]\n\nlast\n', 'p(a(a) b)|p(arr[1])|p(last)'],
    ['[1]: http://x.test\n', 0, '[1]: http://x.test\n\narr\\[1]\n', 'p(arr[1])'],
  ])('does not make a link of a typed text when a definition of %j has its name', async (text, at, expected, outline) => {
    const saved = await after(text, insert(at, 'arr[1]'))
    expect(saved).toBe(expected)
    expect((await makeComposer(saved, true)).outline()).toBe(outline)
  })

  it.each([
    ['a definition after the only block', 'one\n\n[a]: http://x.test\n', 'oXne\n\n[a]: http://x.test\n'],
    ['definitions before the only block', '[a]: http://x.test\n[b]: http://y.test\n\nend\n', '[a]: http://x.test\n[b]: http://y.test\n\neXnd\n'],
    ['the definition that the edited block used', 'see [a]\n\n[a]: http://x.test\n[b]: http://y.test\n', 'sXee [a](http://x.test)\n\n[a]: http://x.test\n[b]: http://y.test\n'],
  ])('keeps %s', async (_name, text, expected) => {
    expect(await after(text, view => typeInto(view, 0))).toBe(expected)
  })

  it.each([
    ['a footnote', 'a[^1]\n\n[^1]: b\n    * c\n', 'arr[^1]', 'a[^1]\n\narr\\[^1]\n\n[^1]: b\n    * c\n'],
    ['a tag', '* b\n    * c\n\na</b>\n', '<b>d', '* b\n    * c\n\n\\<b>d\n\na</b>\n'],
  ])('does not make %s of a typed text when another block has its partner', async (_name, text, typed, expected) => {
    expect(await after(text, insert(1, typed))).toBe(expected)
  })

  it('needs an empty line and an escape for one block', async () => {
    expect(await after('# arr\ntext\n\n[1]: http://x.test\n', (view) => {
      view.dispatch(view.state.tr.insertText('[1]', 4).setNodeMarkup(0, view.state.schema.nodes.paragraph))
    })).toBe('arr\\[1]\n\ntext\n\n[1]: http://x.test\n')
  })

  it('leaves a link as it is when only an edited block hides its definition', async () => {
    // Without its end, the comment takes the quote with the definition also. The escape gives both back.
    expect(await after('see [a]\n\n<!-- b -->\n\n> [a]: http://x.test\n', view => view.dispatch(view.state.tr.delete(startOf(view, 2) - 5, startOf(view, 2) - 1))))
      .toBe('see [a]\n\n\\<!-- b\n\n> [a]: http://x.test\n')
  })

  it('keeps each other block when an edited one has no form that reads back', async () => {
    // The editor shows the HTML block as one text. After the edit, its second line is Markdown, and no escape helps in it.
    expect(await after('* a\n    * b\n\n<br />\n[a][1]\n\nend\n===\n\n[1]: http://x.test\n[2]: http://y.test\n', view => view.dispatch(view.state.tr.insertText('X', startOf(view, 1) + 1))))
      .toBe('* a\n    * b\n\nX<br />\n[a][1]\n\nend\n===\n\n[1]: http://x.test\n[2]: http://y.test\n')
  })

  it('keeps the definitions between the blocks when the user edits all of them', async () => {
    const text = '[a]: http://a.test\n\none [a]\n\n[b]: http://b.test\n\ntwo [b]\n\n[c]: http://c.test\n'
    expect(await after(text, (view) => {
      typeInto(view, 0)
      typeInto(view, 1)
    })).toBe('[a]: http://a.test\n\noXne [a](http://a.test)\n\n[b]: http://b.test\n\ntXwo [b](http://b.test)\n\n[c]: http://c.test\n')
  })

  it('writes a text after the definitions when the source has nothing else', async () => {
    expect(await after('[a]: http://x.test\n', insert(0, 'new'))).toBe('[a]: http://x.test\n\nnew\n')
    expect(await after('', insert(0, 'new'))).toBe('new')
    expect(await after('\n \n', insert(0, 'new'))).toBe('new\n \n')
  })

  it('adds no empty line at the end of the text when the user removes the last block behind a definition', async () => {
    expect(await after('a\n===\n\n[a]: http://x.test\n\nb\n', remove(1))).toBe('a\n===\n\n[a]: http://x.test\n')
  })

  it('keeps the definitions and both ends of a text when the parser cannot tell the places of the blocks', async () => {
    const text = '\uFEFF\n# a #\n\n[a]: http://x.test\n\n> c\n>\n> [b]: <c d>\n\nsee [a]\n\n'
    expect(await after(text, (view) => {
      view.dispatch(view.state.tr.setMeta(markdownSourceKey, { source: { ...sourceOf(view), blocks: null, detached: [] } }))
      insert(1, '[b]')(view)
    })).toBe('\uFEFF\n# a\n\n\\[b]\n\n> c\n\nsee [a](http://x.test)\n\n[a]: http://x.test\n[b]: <c d>\n\n')
  })

  it('takes no indentation of the source for a new text', async () => {
    const text = '    npm run build\n    npm test\n'
    expect(await after(text, view => typeInto(view, 0))).toBe('```\nnXpm run build\nnpm test\n```\n')
    expect(await after(`\n \n${text}`, (view) => {
      insert(1, 'Use bun.')(view)
      remove(0)(view)
    })).toBe('\n \nUse bun.\n')
    const noted = '    npm test\n\nUse tabs[^1].\n\n[^1]: Why.\n'
    expect(await after(noted, view => typeInto(view, 1))).toBe(noted.replace('Use', 'UXse'))
    expect(await after(noted, view => typeInto(view, 0))).toBe(noted.replace('    npm test', '```\nnXpm test\n```'))
  })

  /** Type a character at the end of the last text. */
  const typeAtEnd = (view: EditorView) => {
    let end = 0
    view.state.doc.descendants((node, position) => {
      if (node.isText)
        end = position + node.nodeSize
    })
    view.dispatch(view.state.tr.insertText('X', end))
  }

  it.each([
    ['a paragraph', 'line one<br />line two\n', 'line one<br />line twoX\n'],
    ['a line of a paragraph', 'a\n<br />\nb\n', 'a\n<br />\nbX\n'],
    ['a bold text', '**a<br />b** **<br />** c\n', '**a<br />b** **<br />** cX\n'],
    ['a heading', '# a<br />b\n', '# a<br />bX\n'],
    ['a list', '- a<br />b\n- c\n', '- a<br />b\n- cX\n'],
    ['another cell of a table', '| x<br />y | z |\n| --- | --- |\n| 1 | 2 |\n', '| x<br />y | z  |\n| -------- | -- |\n| 1        | 2X |\n'],
  ])('keeps the line break tag in %s', async (_name, text, expected) => {
    expect(await after(text, typeAtEnd)).toBe(expected)
  })

  it('writes no line break tag for an empty cell and an empty item', async () => {
    expect(await after('| x | z |\n| - | - |\n| <br /> | y |\n', typeAtEnd)).toBe('| x | z  |\n| - | -- |\n|   | yX |\n')
    expect(await after('- <br />\n- [ ] <br />\n- a\n', typeAtEnd)).not.toContain('<br />')
  })

  it('notices that the user deleted a line break tag', async () => {
    expect(await after('one<br />two\n', view => view.dispatch(view.state.tr.delete(4, 5)))).toBe('onetwo\n')
  })

  it.each([
    ['a comment', '<!-- a\n\nb\n\n\n  * c -->\n', '<!-- a\n\nb\n\n\n  * c -->X\n'],
    ['a comment in a quote', '> <!-- a\n>\n> b -->\n', '> <!-- a\n>\n> b -->X\n'],
    ['a comment in a list', '- c\n\n  <!-- a\n\n  b -->\n', '- c\n\n  <!-- a\n\n  b -->X\n'],
    ['a script', '<script>\na[0] * b_c_\n\n# d\n</script>\n', '<script>\na[0] * b_c_\n\n# d\n</script>X\n'],
  ])('writes %s with an empty line as it stands in the editor', async (_name, text, expected) => {
    expect(await after(text, typeAtEnd)).toBe(expected)
  })

  it.each([
    ['a text', '<!-- a\n\nb\n\n\nc -->\n\nend\n', '<X!-- a\n\nb\n\n\nc -->\n\nend\n'],
    ['a quote', '> <!-- a\n>\n> b -->\n\nend\n', '> <X!-- a\n>\n> b -->\n\nend\n'],
  ])('writes the empty lines of %s that is a comment no longer', async (_name, text, expected) => {
    expect(await after(text, view => typeInto(view, 0))).toBe(expected)
  })

  it('does not let a comment without its end take the next block', async () => {
    const saved = await after('<!-- a\n\nb -->\n\nend\n', view => view.dispatch(view.state.tr.delete(10, 14)))
    expect((await makeComposer(saved, true)).outline()).toBe('p(<!-- a)|p(b)|p(end)')
  })

  it.each([
    ['removes a block', remove(2), '# T\ntext\n\n\n* c\n'],
    ['removes the first block', remove(0), 'text\n\n~~~\nb\n~~~\n\n\n* c\n'],
    ['removes the last block', remove(3), '# T\ntext\n\n~~~\nb\n~~~\n'],
    ['adds a block', insert(2, 'new'), '# T\ntext\n\nnew\n\n~~~\nb\n~~~\n\n\n* c\n'],
    ['adds a block before two empty lines', insert(3, 'new'), '# T\ntext\n\n~~~\nb\n~~~\n\nnew\n\n\n* c\n'],
    ['adds a block directly after a heading', insert(1, 'new'), '# T\n\nnew\n\ntext\n\n~~~\nb\n~~~\n\n\n* c\n'],
    ['adds a block at the end', insert(4, 'new'), '# T\ntext\n\n~~~\nb\n~~~\n\n\n* c\n\nnew\n'],
    ['adds an empty line between two blocks', insert(2, ''), '# T\ntext\n\n\n~~~\nb\n~~~\n\n\n* c\n'],
    ['adds an empty line at the end', insert(4, '', ''), '# T\ntext\n\n~~~\nb\n~~~\n\n\n* c\n'],
  ])('%s, and keeps the text around it', async (_name, edit, expected) => {
    expect(await after('# T\ntext\n\n~~~\nb\n~~~\n\n\n* c\n', edit)).toBe(expected)
  })

  it('keeps two blocks apart when the edited one needs an empty line now', async () => {
    // A heading needs no empty line after it, and a paragraph does.
    const toParagraph = (view: EditorView) => view.dispatch(view.state.tr.setNodeMarkup(0, view.state.schema.nodes.paragraph))
    expect(await after('# T\ntext\n\n* c\n', toParagraph)).toBe('T\n\ntext\n\n* c\n')
  })

  it('writes an edited block as the user typed it, without the escapes of a draft', async () => {
    const saved = await after('* a\n\nold\n\nend\n', (view) => {
      const at = view.state.doc.child(0).nodeSize + 1
      view.dispatch(view.state.tr.insertText('cp ~/a_b src/*.ts arr[0] ', at))
    })
    expect(saved).toBe('* a\n\ncp ~/a_b src/*.ts arr[0] old\n\nend\n')
  })

  it('keeps the lines of an edited paragraph and the forms inside of an edited list', async () => {
    expect(await after('one\ntwo\nthree\n', view => typeInto(view, 0))).toBe('oXne\ntwo\nthree\n')
    expect(await after('+ a\n+ b\n  c\n', view => typeInto(view, 0))).toBe('+ aX\n+ b\n  c\n')
  })

  /** Insert a list with one item. A list that nobody typed has no marker. */
  const insertList = (at: number, name: 'bullet_list' | 'ordered_list', attributes?: Record<string, string>) => (view: EditorView) => {
    const { schema } = view.state
    const item = schema.nodes.list_item!.create(null, schema.nodes.paragraph!.create(null, schema.text('NEW')))
    view.dispatch(view.state.tr.insert(startOf(view, at), schema.nodes[name]!.create(attributes, item)))
  }

  it.each<[string, string, (view: EditorView) => void, string]>([
    ['a heading and an underlined one', '# A #\nPart\n----\nmore\n', insert(1, 'NEW'), '# A #\n\nNEW\n\nPart\n----\nmore\n'],
    ['a list and the next one', '- a\n    - b\n\n* c\n    * d\n', insertList(1, 'bullet_list', { marker: '*' }), '- a\n    - b\n\n+ NEW\n\n* c\n    * d\n'],
    ['a text and a list', 'a\n\n1. b\n1. c\n', insertList(1, 'ordered_list'), 'a\n\n1) NEW\n\n1. b\n1. c\n'],
  ])('adds a block between %s without a change of them', async (_name, text, edit, expected) => {
    expect(await after(text, edit)).toBe(expected)
  })

  it.each([
    // With one marker, Markdown reads one list.
    ['two lists', '- a\n    - b\n\ntext\n\n- c\n    - d\n', '- a\n    - b\n\n* c\n  - d\n'],
    ['three lists', '- a\n\ntext\n\n- b\n\n* c\n    * d\n', '- a\n\n+ b\n\n* c\n    * d\n'],
    // Behind a list, an indentation belongs to the item.
    ['a list and an indented code', '* a\n    * b\n\ntext\n\n    c\n', '* a\n    * b\n\n```\nc\n```\n'],
  ])('writes one of %s in another form when an edit brings them together', async (_name, text, expected) => {
    expect(await after(text, remove(1))).toBe(expected)
  })

  it('gives the source back after the user reverted an edit by hand', async () => {
    const text = FORMS.Korean!
    const { view, saved } = await makeComposer(text, true)
    typeInto(view, 0)
    expect(saved()).not.toBe(text)
    view.dispatch(view.state.tr.delete(2, 3))
    expect(saved()).toBe(text)
  })

  it('saves nothing for an emptied document', async () => {
    const { clear, saved } = await makeComposer('a\n\nb\n', true)
    clear()
    expect(saved()).toBe('')
  })

  it('leaves the composer of the chat as it is, which loads a draft with its escapes', async () => {
    expect((await makeComposer('arr\\[0]\n')).saved()).toBe('arr[0]')
  })

  describe('after random edits', () => {
    /** Blocks that need each other, or that have another form than the export. Beside a new neighbor, only two lists need another form. */
    const BLOCKQUOTE_REF = '> p\n>\n> [g]: http://z.test'
    const BLOCKS = [
      'a[^1] b[^n]',
      '[^1]: c\n\n    d',
      '[^n]: e',
      '<details>\n<summary>f</summary>',
      '</details>',
      'g <b>h',
      'i</b> j',
      '[k][1] and [g]\nl',
      '![m][g]\n===',
      '[1]: http://x.test',
      '[g]: <n o.md>\n[unused]: http://y.test',
      BLOCKQUOTE_REF,
      '* q\n    * r[^1]',
      '1) s\n1) t [g]',
      '|u|v|\n|--|:-:|\n|[1]|w & x|',
      '# y #',
      '~~~\nz\n\n[1]\n~~~',
      '***',
    ]
    const LIST = /^[*\d]/
    const typesOf = (view: EditorView) => view.state.doc.children.map(block => block.type.name)

    it.each(Array.from({ length: 40 }, (_, seed) => seed))('keeps each definition and each untouched block (seed %i)', async (seed) => {
      let state = seed + 1
      const random = (end: number) => {
        state = (Math.imul(state, 1103515245) + 12345) & 0x7FFFFFFF
        return (state >> 8) % end
      }
      const picked = Array.from({ length: 4 + random(6) }, () => BLOCKS[random(BLOCKS.length)]!)
        // Two lists in a row need two markers.
        .filter((block, index, blocks) => !LIST.test(block) || !LIST.test(blocks[index - 1] ?? ''))
      const text = `${picked.join('\n\n')}\n`
      const { view, saved } = await makeComposer(text, true)
      const loaded = view.state
      const { blocks, detached } = sourceOf(view)
      const slice = ({ from, to }: { from: number, to: number }) => text.slice(from, to)
      const pieces = blocks!.map(block => slice(block!))
      for (let round = 0; round < 6; round++) {
        view.updateState(loaded)
        const block = random(pieces.length)
        const kept = [...pieces]
        switch (random(3)) {
          case 0:
            insert(block, 'NEW')(view)
            break
          case 1:
            if (LIST.test(pieces[block - 1] ?? '') && LIST.test(pieces[block + 1] ?? ''))
              continue
            remove(block)(view)
            kept.splice(block, 1)
            break
          default:
            if (view.state.doc.child(block).isTextblock)
              typeBehind(block)(view)
            else if (!typeInto(view, block))
              continue
            kept.splice(block, 1)
        }
        if (view.state.doc.childCount === 1 && kept.length === 0)
          continue
        const result = saved()
        // Each piece stands behind the one before it.
        const missing = (parts: readonly string[]) => {
          let from = 0
          return parts.filter((part) => {
            const at = result.indexOf(part, from)
            if (at >= 0)
              from = at + part.length
            return at < 0
          })
        }
        expect(missing(kept)).toEqual([])
        expect(missing(detached.map(slice))).toEqual([])
        if (picked.includes(BLOCKQUOTE_REF))
          expect(result).toContain('[g]: http://z.test')
        expect(result.endsWith('\n') && !result.endsWith('\n\n')).toBe(true)
        expect(typesOf((await makeComposer(result, true)).view)).toEqual(typesOf(view))
      }
    })
  })
})
