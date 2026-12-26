import type { Node } from '@milkdown/prose/model'
import type { EditorView } from '@milkdown/prose/view'
import { clipboard } from '@milkdown/plugin-clipboard'
import { AllSelection, TextSelection } from '@milkdown/prose/state'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { makeEditorAtCaret } from '~/test-support/milkdownEditor'
import { pasteEvent } from '~/test-support/pasteEvent'
import { createMarkdownPastePlugin } from './inputPlugins'

const DATA_IMAGE = 'data:image/png;base64,AAAA'

/** The `src` of each image in `doc`, in the order of the document. */
function imageSources(doc: Node): string[] {
  const sources: string[] = []
  doc.descendants((node) => {
    if (node.type.name === 'image')
      sources.push(node.attrs.src)
  })
  return sources
}

/** Every text that `doc` holds, also the raw HTML of a Markdown text. */
function allText(doc: Node): string {
  let text = ''
  doc.descendants((node) => {
    text += node.text ?? node.attrs.value ?? ''
  })
  return text
}

/** Pastes `data` into the editor through the DOM event, so that every paste plugin runs. */
function paste(view: EditorView, data: Record<string, string>) {
  view.dom.dispatchEvent(pasteEvent({ data }))
}

/** What VS Code states beside the text of a file in `language`. */
const fromVsCode = (language: string | null) => ({ 'vscode-editor-data': JSON.stringify({ mode: language }) })

describe('createMarkdownPastePlugin', () => {
  const leftOut = vi.fn()
  const plugins = () => [createMarkdownPastePlugin(leftOut), clipboard]

  beforeEach(() => {
    leftOut.mockClear()
  })

  /** Waits for the notice, which the plugin queues in a microtask. */
  async function expectNotices(count: number) {
    await Promise.resolve()
    expect(leftOut).toHaveBeenCalledTimes(count)
  }

  it.each([
    ['a data: image', `<p>before<img src="${DATA_IMAGE}">after</p>`],
    ['an uppercase data: image after a space', '<p>before<img src="  DATA:image/png;base64,AAAA">after</p>'],
  ])('leaves %s out of pasted HTML and keeps the text around it', async (_label, html) => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/html': html })

    expect(imageSources(view.state.doc)).toEqual([])
    expect(view.state.doc.textContent).toBe('beforeafter')
    await expectNotices(1)
  })

  it('leaves data: images out of pasted Markdown and keeps its formatting', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/plain': `**Note:**\n![](${DATA_IMAGE})` })

    expect(imageSources(view.state.doc)).toEqual([])
    expect(view.dom.querySelector('strong')?.textContent).toBe('Note:')
    expect(view.state.doc.textContent.trim()).toBe('Note:')
    await expectNotices(1)
  })

  it('leaves out a data: image that Markdown defines as a reference', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/plain': `see ![shot][a] here\n\n[a]: ${DATA_IMAGE}` })

    expect(allText(view.state.doc)).not.toContain('data:')
    expect(imageSources(view.state.doc)).toEqual([])
  })

  it.each([
    ['a tag between words', `see <img src="${DATA_IMAGE}"> here`, 'see here'],
    ['a tag in a block of HTML', `<p>a<img alt="x > y" src='${DATA_IMAGE}'>b</p>`, '<p>ab</p>'],
  ])('leaves %s out of pasted Markdown when the tag holds a data: image', async (_label, markdown, text) => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/plain': markdown })

    expect(allText(view.state.doc)).toBe(text)
    await expectNotices(1)
  })

  it.each([
    ['HTML', { 'text/html': `<img src="${DATA_IMAGE}">` }],
    ['HTML with two paragraphs', { 'text/html': `<p><img src="${DATA_IMAGE}"></p><p><img src="${DATA_IMAGE}"></p>` }],
    ['Markdown', { 'text/plain': `![](${DATA_IMAGE})` }],
    ['Markdown with block syntax', { 'text/plain': `- ![](${DATA_IMAGE})` }],
    ['a raw tag', { 'text/plain': `<img src="${DATA_IMAGE}">` }],
    ['Markdown from VS Code', { 'text/plain': `![](${DATA_IMAGE})`, 'text/html': `<div>![](${DATA_IMAGE})</div>`, ...fromVsCode('markdown') }],
    ['both HTML and Markdown', { 'text/plain': `![](${DATA_IMAGE})`, 'text/html': `<img src="${DATA_IMAGE}">` }],
  ])('keeps the selected text when %s holds only data: images', async (_label, data) => {
    const { view } = await makeEditorAtCaret('keep selected end^', plugins())
    view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 6, 14)))
    paste(view, data)

    expect(view.state.doc.textContent).toBe('keep selected end')
    expect(view.state.selection.from).toBe(6)
    expect(view.state.selection.to).toBe(14)
    await expectNotices(1)
  })

  it.each([
    ['rich HTML', { 'text/html': '<p>ok<img src="https://example.com/a.png"></p>' }, 'ok'],
    ['a Markdown image alone', { 'text/plain': '![](https://example.com/a.png)' }, ''],
    ['Markdown with block syntax', { 'text/plain': '**Note:**\n![](https://example.com/a.png)' }, 'Note:'],
  ])('keeps an image with a web address in %s', async (_label, data, text) => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, data)

    expect(imageSources(view.state.doc)).toEqual(['https://example.com/a.png'])
    expect(view.state.doc.textContent.trim()).toBe(text)
    await expectNotices(0)
  })

  it('keeps a raw tag whose data: address is not its source', async () => {
    const tag = `<img data-src="${DATA_IMAGE}" src="https://example.com/a.png">`
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/plain': `see ${tag} here` })

    expect(allText(view.state.doc)).toBe(`see ${tag} here`)
    await expectNotices(0)
  })

  it.each([
    ['a fence', { 'text/plain': `\`\`\`html\n<img src="${DATA_IMAGE}">\n\`\`\`` }, 'code_block', `<img src="${DATA_IMAGE}">`],
    ['a code span', { 'text/plain': `\`![](${DATA_IMAGE})\`` }, 'paragraph', `![](${DATA_IMAGE})`],
    ['code from VS Code', { 'text/plain': `const a = <img src="${DATA_IMAGE}" />`, ...fromVsCode('typescriptreact') }, 'code_block', `const a = <img src="${DATA_IMAGE}" />`],
  ])('keeps a data: image in %s, because it is code', async (_label, data, block, text) => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, data)

    expect(view.state.doc.firstChild?.type.name).toBe(block)
    expect(view.state.doc.textContent).toBe(text)
    await expectNotices(0)
  })

  // A queued message of `leapmux agent send --file` can hold such an image. An edit of the
  // user must not remove what the application loaded.
  it('keeps a data: image of the loaded document when the user edits the text', async () => {
    const { view } = await makeEditorAtCaret(`before ![shot](${DATA_IMAGE}) after^`, plugins())
    view.dispatch(view.state.tr.insertText('X', 1))

    expect(imageSources(view.state.doc)).toEqual([DATA_IMAGE])
    expect(view.state.doc.textContent).toBe('Xbefore  after')
    await expectNotices(0)
  })

  it('keeps a data: image that the user drags inside the editor', async () => {
    const { view } = await makeEditorAtCaret(`before ![shot](${DATA_IMAGE}) after^`, plugins())
    const slice = new AllSelection(view.state.doc).content()
    let moved = slice
    const transform = () => {
      moved = slice
      view.someProp('transformPasted', (handler) => {
        moved = handler(moved, view, false)
      })
    }
    transform()
    expect(imageSources(moved.content.firstChild!)).toEqual([])
    view.dragging = { slice, move: true }
    transform()
    expect(imageSources(moved.content.firstChild!)).toEqual([DATA_IMAGE])
    await expectNotices(1)
  })

  it('makes a code block of code from VS Code that holds Markdown syntax', async () => {
    const code = '# add one\ndef f(x):\n    return x + 1'
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/plain': code, 'text/html': `<div>${code}</div>`, ...fromVsCode('python') })

    const block = view.state.doc.firstChild
    expect(block?.type.name).toBe('code_block')
    expect(block?.attrs.language).toBe('python')
    expect(block?.textContent).toBe(code)
  })

  it.each([
    ['Markdown from VS Code', fromVsCode('markdown')],
    ['VS Code data without a language', fromVsCode(null)],
    ['VS Code data that does not parse', { 'vscode-editor-data': '{' }],
  ])('reads %s as Markdown', async (_label, data) => {
    const { view } = await makeEditorAtCaret('^', plugins())
    paste(view, { 'text/plain': '# title\n- a', ...data })

    expect(view.dom.querySelector('h1')?.textContent).toBe('title')
    expect(view.dom.querySelector('li')?.textContent).toBe('a')
  })

  it('gives a text without a format the marks at the caret', async () => {
    const { view } = await makeEditorAtCaret('**bo^ld**', plugins())
    paste(view, { 'text/plain': 'XX' })

    expect(view.dom.querySelector('strong')?.textContent).toBe('boXXld')
  })

  it('leaves a data: image out of a paste at a caret inside a code span', async () => {
    const { view } = await makeEditorAtCaret('`co^de`', plugins())
    paste(view, { 'text/plain': `![](${DATA_IMAGE})` })

    expect(imageSources(view.state.doc)).toEqual([])
    await expectNotices(1)
  })

  describe('at a caret inside a code block', () => {
    it.each([
      ['template literals', `const a = \`x\`\nconst b = \`y \${a}\``],
      ['a command substitution', 'echo `date`'],
      ['a text without backticks', 'x = 1'],
    ])('keeps %s as they are', async (_label, code) => {
      const { view } = await makeEditorAtCaret('```ts\n^\n```', plugins())
      paste(view, { 'text/plain': code })
      expect(view.state.doc.firstChild?.textContent).toBe(code)
    })

    it.each([
      ['a code span that is the whole text', '`myVariable`', 'myVariable'],
      ['a code span in double backticks', '``a`b``', 'a`b'],
      ['a fence, and not the template literal in it', '```ts\nconst a = `x`\n```', 'const a = `x`'],
    ])('takes the delimiters off %s', async (_label, pasted, code) => {
      const { view } = await makeEditorAtCaret('```ts\n^\n```', plugins())
      paste(view, { 'text/plain': pasted })
      expect(view.state.doc.firstChild?.textContent).toBe(code)
    })
  })
})
