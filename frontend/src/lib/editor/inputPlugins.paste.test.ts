import { clipboard } from '@milkdown/plugin-clipboard'
import { DOMParser } from '@milkdown/prose/model'
import { describe, expect, it } from 'vitest'
import { makeEditorAtCaret } from '~/test-support/milkdownEditor'
import { createMarkdownPastePlugin } from './inputPlugins'

function imageSources(doc: Parameters<typeof collectImages>[0]): string[] {
  return collectImages(doc)
}

function collectImages(doc: { descendants: (fn: (node: { type: { name: string }, attrs: Record<string, unknown> }) => void) => void }): string[] {
  const sources: string[] = []
  doc.descendants((node) => {
    if (node.type.name === 'image' && typeof node.attrs.src === 'string')
      sources.push(node.attrs.src)
  })
  return sources
}

function dispatchClipboardPaste(target: HTMLElement, data: Record<string, string>): ClipboardEvent {
  const event = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
  Object.defineProperty(event, 'clipboardData', {
    value: {
      files: [],
      items: [],
      types: Object.keys(data),
      getData: (type: string) => data[type] ?? '',
    },
  })
  target.dispatchEvent(event)
  return event
}

describe('createMarkdownPastePlugin', () => {
  const plugins = () => [createMarkdownPastePlugin(), clipboard]

  it('strips data URL images from pasted rich HTML while keeping surrounding text', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    const wrapper = document.createElement('div')
    wrapper.innerHTML = '<p>before<img src="data:image/png;base64,AAAA">after</p>'
    const rawSlice = DOMParser.fromSchema(view.state.schema).parseSlice(wrapper)
    const transformed = view.someProp('transformPasted', fn => fn(rawSlice, view, false)) ?? rawSlice
    view.dispatch(view.state.tr.replaceSelection(transformed))

    expect(imageSources(view.state.doc)).toEqual([])
    expect(view.state.doc.textContent).toBe('beforeafter')
  })

  it('strips whitespace-padded uppercase DATA URL images from pasted HTML', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    const wrapper = document.createElement('div')
    wrapper.innerHTML = '<p>keep<img src="  DATA:image/png;base64,AAAA">text</p>'
    const rawSlice = DOMParser.fromSchema(view.state.schema).parseSlice(wrapper)
    const transformed = view.someProp('transformPasted', fn => fn(rawSlice, view, false)) ?? rawSlice
    view.dispatch(view.state.tr.replaceSelection(transformed))

    expect(imageSources(view.state.doc)).toEqual([])
    expect(view.state.doc.textContent).toBe('keeptext')
  })

  it('strips standalone Markdown data URL images pasted through the clipboard plugin', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    dispatchClipboardPaste(view.dom, {
      'text/plain': '![](data:image/png;base64,AAAA)',
    })

    expect(imageSources(view.state.doc)).toEqual([])
  })

  it('strips data URL images from pasted Markdown with syntax while keeping formatting', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    dispatchClipboardPaste(view.dom, {
      'text/plain': '**Note:**\n![](data:image/png;base64,AAAA)',
    })

    expect(imageSources(view.state.doc)).toEqual([])
    expect(view.dom.querySelector('strong')?.textContent).toBe('Note:')
    expect(view.state.doc.textContent.trim()).toBe('Note:')
  })

  it('preserves non-data image URLs in pasted HTML and Markdown', async () => {
    const { view } = await makeEditorAtCaret('^', plugins())
    const wrapper = document.createElement('div')
    wrapper.innerHTML = '<p>ok<img src="https://example.com/a.png"></p>'
    const rawSlice = DOMParser.fromSchema(view.state.schema).parseSlice(wrapper)
    const transformed = view.someProp('transformPasted', fn => fn(rawSlice, view, false)) ?? rawSlice
    view.dispatch(view.state.tr.replaceSelection(transformed))

    expect(imageSources(view.state.doc)).toEqual(['https://example.com/a.png'])
    expect(view.state.doc.textContent).toBe('ok')
  })
})
