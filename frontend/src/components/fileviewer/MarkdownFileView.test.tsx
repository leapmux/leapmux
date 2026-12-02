import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { MarkdownFileView } from '~/components/fileviewer/MarkdownFileView'
import { TextFileView } from '~/components/fileviewer/TextFileView'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { composedTextContent, queryComposed } from '~/test-support/shadowDomQueries'
import { splitPaneMarkdown } from './FileViewer.css'

afterEach(() => {
  vi.restoreAllMocks()
  resetPierreWorkerPoolForTests()
})

function selectFirstTextInShadow(container: HTMLElement): () => void {
  const line = queryComposed(container, '[data-line]')!
  const walker = document.createTreeWalker(line, NodeFilter.SHOW_TEXT)
  const textNode = walker.nextNode() as Text
  const range = document.createRange()
  range.setStart(textNode, 0)
  range.setEnd(textNode, textNode.data.length)
  const selection = window.getSelection()!
  selection.removeAllRanges()
  selection.addRange(range)
  const stub = vi.fn(() => [range])
  Object.defineProperty(selection, 'getComposedRanges', {
    configurable: true,
    value: stub,
  })
  document.dispatchEvent(new Event('selectionchange'))
  return () => {
    delete (selection as { getComposedRanges?: unknown }).getComposedRanges
    selection.removeAllRanges()
    document.dispatchEvent(new Event('selectionchange'))
  }
}

function renderFile(text: string, mode: 'render' | 'split') {
  const content = new TextEncoder().encode(text)
  return render(() => (
    <MarkdownFileView content={content} filePath="README.md" totalSize={content.length} mode={mode} />
  ))
}

// The stand-in Worker of the jsdom tests renders the Markdown, so each test waits
// for its reply before it reads the body.
describe('MarkdownFileView', () => {
  it('renders the file as Markdown in render mode', async () => {
    const { container } = renderFile('# Read me\n\n- one\n- two\n', 'render')
    await settleWorkerReplies()

    const body = container.querySelector(`.${markdownContent}`)
    expect(body?.querySelector('h1')?.textContent).toBe('Read me')
    expect(body?.querySelectorAll('li')).toHaveLength(2)
  })

  it('renders the Markdown pane beside the source in split mode', async () => {
    const { container } = renderFile('# Split\n', 'split')
    await settleWorkerReplies()

    const pane = container.querySelector(`.${splitPaneMarkdown}`)
    expect(pane?.classList.contains(markdownContent)).toBe(true)
    expect(pane?.querySelector('h1')?.textContent).toBe('Split')
  })

  it('renders a large file in full as Markdown, with no plain-text display', async () => {
    const sections = Array.from({ length: 2_000 }, (_, i) => `## Section ${i}\n\n${'text '.repeat(20)}`)
    const { container } = renderFile(sections.join('\n\n'), 'render')
    await settleWorkerReplies()

    const headings = container.querySelectorAll('h2')
    expect(headings).toHaveLength(2_000)
    expect(headings[1_999]?.textContent).toBe('Section 1999')
    expect(container.querySelector('pre')).toBeNull()
  })

  it('holds Pierre re-renders during active text selection in TextFileView and MarkdownFileView split mode', async () => {
    const encoder = new TextEncoder()
    const [textContent, setTextContent] = createSignal(encoder.encode('const before = 1\n'))
    const textView = render(() => (
      <TextFileView content={textContent()} filePath="sample.ts" totalSize={textContent().length} />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(textView.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })

    const clearTextSel = selectFirstTextInShadow(textView.container)
    await new Promise(resolve => requestAnimationFrame(resolve))
    setTextContent(encoder.encode('const after = 2\n'))
    await settleWorkerReplies()
    expect(composedTextContent(textView.container)).toContain('const before = 1')
    expect(composedTextContent(textView.container)).not.toContain('const after = 2')

    clearTextSel()
    await new Promise(resolve => requestAnimationFrame(resolve))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(composedTextContent(textView.container)).toContain('const after = 2')
    })
    textView.unmount()

    const [mdContent, setMdContent] = createSignal(encoder.encode('# Before split\n'))
    const mdView = render(() => (
      <MarkdownFileView content={mdContent()} filePath="README.md" totalSize={mdContent().length} mode="split" />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(mdView.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })

    const clearMdSel = selectFirstTextInShadow(mdView.container)
    await new Promise(resolve => requestAnimationFrame(resolve))
    setMdContent(encoder.encode('# After split\n'))
    await settleWorkerReplies()
    expect(composedTextContent(mdView.container.querySelector('diffs-container')!)).toContain('# Before split')
    expect(composedTextContent(mdView.container.querySelector('diffs-container')!)).not.toContain('# After split')

    clearMdSel()
    await new Promise(resolve => requestAnimationFrame(resolve))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(composedTextContent(mdView.container.querySelector('diffs-container')!)).toContain('# After split')
    })
    mdView.unmount()
  })
})
