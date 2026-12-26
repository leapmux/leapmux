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
  'code with a long fence': '````md\n```\nx\n```\n````\nend\n',
  'the definitions of links': '[a][1], [b], and ![c][1]\n\n[1]: http://x.test "T"\n[b]: <docs/b c.md>\n\nlast\n',
  'a definition at the start': '[1]: http://x.test\n\n[a][1]\n\nlast\n',
  'a footnote': 'a[^1]\n\n[^1]: note\n\nb\n',
  'links with their own path': 'see [a.md](a.md), <http://x.test>, http://x.test/a_b, and <ftp://x.test>\n\nend\n',
  'HTML': '<!-- c -->\n\ntext <br/> more\n\n<details>\n<summary>S</summary>\n\nbody\n\n</details>\n\n<div>\nx\n</div>\n',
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

/** Type a character into the first text of a top-level block. A block without a text, such as a divider, gives false. */
function typeInto(view: EditorView, block: number): boolean {
  let start = 0
  for (let index = 0; index < block; index++)
    start += view.state.doc.child(index).nodeSize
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
    // Each edit reads the whole document again, so a long one takes every fifth block.
    const step = name === 'CONTRIBUTING.md'
      ? 5
      : 1
    expect(editEachBlock(await makeComposer(text, true), text, step)).toBeGreaterThan(10)
  }, 60_000)

  /** The text after `edit`, which gets the editor with `text`. */
  async function after(text: string, edit: (view: EditorView) => void): Promise<string> {
    const { view, saved } = await makeComposer(text, true)
    edit(view)
    return saved()
  }
  const remove = (from: number, count = 1) => (view: EditorView) => {
    const offset = (index: number) => Array.from({ length: index }, (_, at) => view.state.doc.child(at).nodeSize).reduce((a, b) => a + b, 0)
    view.dispatch(view.state.tr.delete(offset(from), offset(from + count)))
  }
  const insert = (at: number, ...blocks: string[]) => (view: EditorView) => {
    const { paragraph } = view.state.schema.nodes
    const offset = Array.from({ length: at }, (_, index) => view.state.doc.child(index).nodeSize).reduce((a, b) => a + b, 0)
    view.dispatch(view.state.tr.insert(offset, blocks.map(text => paragraph!.create(null, text === ''
      ? null
      : view.state.schema.text(text)))))
  }

  it('keeps a definition for the other links, also when it stood in the edited block', async () => {
    // The quote loses the definition, because the editor writes the address into each link of an edited block.
    const text = '> [q][1]\n>\n> [1]: http://x.test\n\nuse [q][1]\n\n* last\n'
    expect(await after(text, view => typeInto(view, 0))).toBe('> [q](http://x.test)X\n\nuse [q](http://x.test)\n\n* last\n')
    expect(await after(text, view => typeInto(view, 1))).toBe('> [q][1]\n>\n> [1]: http://x.test\n\nuXse [q](http://x.test)\n\n* last\n')
  })

  it('does not make a link of a typed text when a definition has its name', async () => {
    const text = '[a][1] b\n\n[1]: http://x.test\n\nlast\n'
    const saved = await after(text, insert(1, 'arr[1]'))
    const again = await makeComposer(saved, true)
    expect(again.outline()).toBe('p(a(a) b)|p(arr[1])|p(last)')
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

  it('separates two lists that an edit brought together', async () => {
    // With one marker, Markdown reads one list. So the second list gets another marker, although nobody edited it.
    expect(await after('- a\n\ntext\n\n- b\n', remove(1))).toBe('- a\n\n* b\n')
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
})
