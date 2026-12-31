import type { ViewerPosition } from '~/components/common/viewerPosition'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { FileDisplayMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { stubElementBox, stubElementBoxAndResize } from '~/components/chat/markdownToc/markdownToc.test-support'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { createViewerPosition } from '~/components/common/viewerPosition'
import { MarkdownFileView } from '~/components/fileviewer/MarkdownFileView'
import { splitNumberedLines, TextFileView } from '~/components/fileviewer/TextFileView'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import {
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
} from '~/lib/linkFragments'
import { _resetLocalMarkdownImageCacheForTest } from '~/lib/localMarkdownImages'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { deferred } from '~/test-support/async'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { pngBytes } from '~/test-support/imageBytes'
import { createManualFrames } from '~/test-support/manualFrames'
import { holdPierrePostRender } from '~/test-support/pierrePostRender'
import { installControllableResizeObserver } from '~/test-support/resizeObserverStub'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { markdownContainer, splitPane, splitPaneMarkdown, splitPaneSource } from './FileViewer.css'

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
  it('keeps the prior Markdown until the replacement is ready', async () => {
    const [content, change] = createSignal(new TextEncoder().encode('# Old title'))
    const view = render(() => <MarkdownFileView content={content()} filePath="report.md" totalSize={content().length} mode="split" />)
    await settleWorkerReplies()
    const heading = view.getByRole('heading')
    const hold = holdWorkerReplies('lib/markdownWorker.ts')
    change(new TextEncoder().encode('# New title'))
    expect(heading.isConnected).toBe(true)
    await hold.releaseNext()
    await waitFor(() => expect(view.getByRole('heading')).toHaveTextContent('New title'))
  })

  it.each(['restore', 'wheel', 'link'] as const)('handles %s while the two split renderers settle independently', async (action) => {
    const encode = new TextEncoder()
    const [content, change] = createSignal(encode.encode(`# Original ${action}\n\n[Jump](#target)\n\n## Target\n\nOld body`))
    const readiness = createRenderReadinessScope({ drawsOwnSkeleton: true })
    const paints = holdPierrePostRender()
    let root: HTMLDivElement | undefined
    const view = render(() => {
      let saved: ViewerPosition | undefined
      const position = createViewerPosition({
        root: () => root,
        key: () => 'split',
        identity: content,
        visible: () => true,
        measurable: readiness.measurable,
        readPosition: () => saved,
        writePosition: (_, value) => { saved = value },
      })
      return (
        <div ref={root}>
          <MarkdownFileView
            content={content()}
            filePath="independent.md"
            totalSize={content().length}
            mode="split"
            position={position}
            viewerReadiness={readiness}
          />
        </div>
      )
    })
    await settleWorkerReplies()
    paints.releasePending()
    await new Promise(resolve => requestAnimationFrame(resolve))
    const rendered = view.container.querySelector(`.${splitPaneMarkdown}`)!.closest<HTMLDivElement>(`.${splitPane}`)!
    const source = view.container.querySelector<HTMLDivElement>(`.${splitPaneSource}`)!
    for (const pane of [rendered, source]) {
      pane.style.overflowY = 'auto'
      Object.defineProperties(pane, {
        scrollHeight: {
          value: pane === rendered
            ? 1200
            : 600,
        },
        clientHeight: { value: 200 },
      })
      pane.getBoundingClientRect = () => new DOMRect(0, 0, 400, 200)
    }
    const frames = createManualFrames()
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(frames.requestFrame)
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(frames.cancelFrame)
    rendered.scrollTop = 420
    source.scrollTop = 70
    const markdown = holdWorkerReplies('lib/markdownWorker.ts')
    change(encode.encode(`# Replacement ${action}\n\n[Jump](#target)\n\n## Target\n\nNew body`))
    await settleWorkerReplies()
    expect(paints.pending()).toBeGreaterThan(0)
    expect(view.getByRole('heading', { name: `Original ${action}` })).toBeVisible()
    expect(readiness.measurable()).toBe(false)
    rendered.scrollTop = 8
    source.scrollTop = 13

    if (action === 'wheel') {
      fireEvent.wheel(source, { deltaY: 80 })
      source.scrollTop = 93
    }
    else if (action === 'link') {
      view.getByRole('heading', { name: 'Target' }).getBoundingClientRect = () => new DOMRect(0, 250, 400, 30)
      fireEvent.click(view.getByRole('button', { name: 'Jump' }))
      expect(rendered.scrollTop).toBeGreaterThan(8)
    }

    const newerRenderedTop = rendered.scrollTop
    await markdown.releaseNext()
    expect(view.getByRole('heading', { name: `Replacement ${action}` })).toBeVisible()
    expect(readiness.measurable()).toBe(false)
    frames.runFrames()
    expect(rendered.scrollTop).toBe(newerRenderedTop)
    expect(source.scrollTop).not.toBe(70)

    if (action === 'wheel') {
      // Layout can deliver scroll after the user cancels restoration.
      fireEvent.scroll(source)
      expect(rendered.scrollTop).toBe(newerRenderedTop)
      fireEvent.scroll(rendered)
      expect(source.scrollTop).toBe(93)
    }

    paints.release()
    expect(readiness.measurable()).toBe(true)
    if (action === 'wheel') {
      // The browser can deliver the final layout scroll before the next frame.
      fireEvent.scroll(source)
      expect(rendered.scrollTop).toBe(newerRenderedTop)
    }
    frames.runFrames()
    expect(rendered.scrollTop).toBe(action === 'restore'
      ? 420
      : newerRenderedTop)
    if (action === 'restore')
      expect(source.scrollTop).toBe(70)
    else if (action === 'wheel')
      expect(source.scrollTop).toBe(93)
    frames.runFrames()
    rendered.scrollTop = 500
    fireEvent.scroll(rendered)
    expect(source.scrollTop).toBe(200)
  })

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
    expect(pane?.querySelector(`.${markdownContent}`)).not.toBeNull()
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

  it('requests sourceLines: true, preserves selectedLines across render/split/source toggles, handles in-file #L links, and clears on Escape', async () => {
    const requests = recordWorkerRequests('lib/markdownWorker.ts')
    const encoder = new TextEncoder()
    const docText = [
      '# Title',
      '',
      'Jump to [line five](#L5).',
      '',
      'Line five paragraph.',
      '',
      '## Details',
      '',
      'Final line.',
    ].join('\n')
    const content = encoder.encode(docText)
    const [mode, setMode] = createSignal<FileDisplayMode>('render')
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
    const onConsumed = vi.fn((_nonce: number) => setTarget(undefined))

    const view = render(() => (
      <MarkdownFileView
        content={content}
        filePath="README.md"
        totalSize={content.length}
        mode={mode()}
        navigationTarget={target()}
        onNavigationConsumed={onConsumed}
      />
    ))
    await settleWorkerReplies()

    expect(requests.some(req => (req as { sourceLines?: boolean }).sourceLines === true)).toBe(true)

    // Clicking an in-file `#L5` link resolves through `onUnresolvedFragment` and marks line 5's block.
    const lineLink = view.container.querySelector<HTMLElement>('[data-fragment-link="#L5"]')!
    fireEvent.click(lineLink)
    await waitFor(() => {
      const selected = view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
      expect(selected).toHaveLength(1)
      expect(selected[0]?.textContent).toBe('Line five paragraph.')
    })

    // Switching to Source preserves line 5 selection in Pierre.
    setMode('source')
    await settleWorkerReplies()
    await waitFor(() => {
      const selectedLine = queryComposed(view.container, '[data-line][data-selected-line]')
      expect(selectedLine?.getAttribute('data-line-num')).toBe('5')
    })

    // Switching back to Preview restores `[data-md-line-selected]` on line 5's block.
    setMode('render')
    await settleWorkerReplies()
    await waitFor(() => {
      const selected = view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
      expect(selected).toHaveLength(1)
      expect(selected[0]?.textContent).toBe('Line five paragraph.')
    })

    // Real anchor jump sets `[data-md-anchor-target]` and clears line selection;
    // subsequent line jump clears stale `[data-md-anchor-target]`.
    setTarget({ fragment: 'details', nonce: 1 })
    await waitFor(() => {
      expect(onConsumed).toHaveBeenCalledWith(1)
      expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Details')
      expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(0)
    })

    setTarget({ fragment: 'L5', nonce: 2 })
    await waitFor(() => {
      expect(onConsumed).toHaveBeenCalledWith(2)
      expect(view.container.querySelector(`[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).toBeNull()
      expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(1)
    })

    // Escape in render mode is ignored while an input has focus or an open dialog exists, then clears once unblocked.
    const input = document.createElement('input')
    document.body.appendChild(input)
    try {
      input.focus()
      fireEvent.keyDown(input, { key: 'Escape' })
      expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(1)
    }
    finally {
      input.remove()
    }

    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    document.body.appendChild(dialog)
    try {
      fireEvent.keyDown(document, { key: 'Escape' })
      expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(1)
    }
    finally {
      dialog.remove()
    }

    const nativeDialog = document.createElement('dialog')
    nativeDialog.setAttribute('open', '')
    const hiddenSheet = document.createElement('div')
    hiddenSheet.setAttribute('role', 'dialog')
    hiddenSheet.setAttribute('aria-hidden', 'true')
    document.body.appendChild(nativeDialog)
    document.body.appendChild(hiddenSheet)
    try {
      fireEvent.keyDown(document, { key: 'Escape' })
      expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(1)
      nativeDialog.removeAttribute('open')

      // Always-mounted closed dialogs (like mobile TabSheet with aria-hidden="true" or closed <dialog>) must not block Escape.
      fireEvent.keyDown(document, { key: 'Escape' })
      expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(0)
    }
    finally {
      hiddenSheet.remove()
      nativeDialog.remove()
    }

    // Escape in source mode clears selection.
    setMode('source')
    await settleWorkerReplies()
    setTarget({ fragment: 'L5', nonce: 3 })
    await waitFor(() => {
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('5')
    })
    fireEvent.keyDown(document, { key: 'Escape' })
    await waitFor(() => {
      expect(queryComposed(view.container, '[data-line][data-selected-line]')).toBeNull()
    })

    // Escape in split mode clears both line selection and anchor target.
    setMode('split')
    await settleWorkerReplies()
    setTarget({ fragment: 'details', nonce: 4 })
    await waitFor(() => {
      expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).not.toBeNull()
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('7')
    })
    fireEvent.keyDown(document, { key: 'Escape' })
    await waitFor(() => {
      expect(view.container.querySelector(`[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).toBeNull()
      expect(queryComposed(view.container, '[data-line][data-selected-line]')).toBeNull()
    })
    view.unmount()
  })

  it('guards split-mode scroll sync across async Pierre reveal and keeps popover closed when link navigation follows a manual gutter click', async () => {
    const paints = holdPierrePostRender()
    const encoder = new TextEncoder()
    const docText = [
      '# Top',
      '',
      'Line three',
      'Line four',
      'Line five',
      '',
      '## Target',
      '',
      'Body text.',
    ].join('\n')
    const content = encoder.encode(docText)
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
    const onConsumed = vi.fn((_nonce: number) => setTarget(undefined))

    const view = render(() => (
      <MarkdownFileView
        content={content}
        filePath="GUIDE.md"
        totalSize={content.length}
        mode="split"
        navigationTarget={target()}
        onNavigationConsumed={onConsumed}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(view.container.querySelector('[data-plain-read-grid][data-selectable-gutter]')).not.toBeNull()
      expect(view.container.querySelectorAll('[data-gutter]').length).toBeGreaterThan(0)
    })

    // Manual gutter click on line 3 opens the quote popover.
    const gutters = view.container.querySelectorAll<HTMLElement>('[data-gutter]')
    const plainLine3 = view.container.querySelector<HTMLElement>('[data-plain-line][data-line-num="3"]')!
    plainLine3.getBoundingClientRect = () => new DOMRect(20, 120, 200, 20)
    fireEvent.click(gutters[2]!)
    expect(view.container.querySelector('[data-testid="quote-selection-popover"]')).not.toBeNull()

    // Now prepare split-pane scroll geometry and trigger a real-anchor jump to `#target`.
    const leftPane = view.container.querySelector(`.${splitPaneMarkdown}`)!.closest<HTMLDivElement>(`.${splitPane}`)!
    const rightPane = view.container.querySelector<HTMLDivElement>(`.${splitPaneSource}`)!
    expect(leftPane).not.toBe(rightPane)
    for (const pane of [
      leftPane,
      rightPane,
    ]) {
      pane.style.overflowY = 'auto'
      Object.defineProperty(pane, 'scrollHeight', { value: 1500, configurable: true })
      Object.defineProperty(pane, 'clientHeight', { value: 300, configurable: true })
      pane.getBoundingClientRect = () => new DOMRect(0, 0, 400, 300)
    }
    const targetHeading = leftPane.querySelector<HTMLElement>('[data-md-anchor="target"]')!
    targetHeading.getBoundingClientRect = () => new DOMRect(0, 400, 300, 24)
    const plainLine7 = rightPane.querySelector<HTMLElement>('[data-plain-line][data-line-num="7"]')!
    plainLine7.getBoundingClientRect = () => new DOMRect(0, 600, 300, 20)

    // Track deferred rAFs with real cancellation so we verify both `cancelAnimationFrame`
    // in `pauseScrollSync()` and `onProgrammaticScroll={pauseScrollSync}` on async Pierre reveal.
    const pendingRafs = new Map<number, FrameRequestCallback>()
    let nextRafId = 1
    const rafSpy = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => {
      const id = nextRafId++
      pendingRafs.set(id, cb)
      return id
    })
    const cancelSpy = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation((id) => {
      pendingRafs.delete(id)
    })
    const flushRafs = () => {
      const batch = Array.from(pendingRafs.values())
      pendingRafs.clear()
      for (const cb of batch)
        cb(16)
    }
    try {
      setTarget({ fragment: 'target', nonce: 10 })
      expect(onConsumed).toHaveBeenCalledWith(10)
      // `pauseScrollSync()` cancelled its earlier rAF when `onProgrammaticScroll` re-armed it.
      expect(cancelSpy).toHaveBeenCalled()
      // Link navigation after manual gutter click must close the quote popover.
      expect(view.container.querySelector('[data-testid="quote-selection-popover"]')).toBeNull()
      // Left pane preserves `[data-md-anchor-target]` and does NOT add `[data-md-line-selected]` during anchor sync.
      expect(targetHeading.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
      expect(leftPane.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(0)

      const savedLeftTop = leftPane.scrollTop
      expect(savedLeftTop).toBeGreaterThan(0)

      // Firing scroll on rightPane while ignoreScroll is paused must not overwrite leftPane.scrollTop.
      rightPane.dispatchEvent(new Event('scroll'))
      expect(leftPane.scrollTop).toBe(savedLeftTop)

      // Flush pending rAFs so ignoreScroll returns to `false` BEFORE Pierre reveals;
      // only `onProgrammaticScroll={pauseScrollSync}` re-arms ignoreScroll during Pierre reveal!
      flushRafs()
      paints.release()
      await settleWorkerReplies()
      // Programmatic reveal scroll on rightPane must still keep leftPane.scrollTop intact.
      rightPane.dispatchEvent(new Event('scroll'))
      expect(leftPane.scrollTop).toBe(savedLeftTop)
      expect(queryAllComposed(rightPane, '[data-line][data-selected-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['7'])
    }
    finally {
      rafSpy.mockRestore()
      cancelSpy.mockRestore()
    }
    view.unmount()
    expect(splitNumberedLines('alpha\r\nbeta\r\n')).toEqual([
      { num: 1, text: 'alpha' },
      { num: 2, text: 'beta' },
    ])
  })

  it('syncs Source pane on in-document split-mode anchor clicks, lets local #L clicks run when external target is retained, and resolves pure lineRange in source mode without worker render', async () => {
    const requests = recordWorkerRequests('lib/markdownWorker.ts')
    const encoder = new TextEncoder()
    const docText = [
      '# Top',
      '',
      'See [Details](#details) or [line five](#L5).',
      '',
      'Line five body.',
      '',
      '## Details',
      '',
      'Detail paragraph.',
    ].join('\n')
    const content = encoder.encode(docText)

    // 1. Opening in source mode with pure lineRange resolves immediately without dispatching a Markdown worker job.
    const sourceOnly = render(() => (
      <MarkdownFileView
        content={content}
        filePath="SOURCE.md"
        totalSize={content.length}
        mode="source"
        navigationTarget={{
          lineRange: { startLine: 5, endLine: 5 },
          nonce: 1,
        }}
      />
    ))
    await waitFor(() => {
      expect(queryComposed(sourceOnly.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('5')
    })
    expect(requests).toHaveLength(0)
    sourceOnly.unmount()

    // 2. In split mode with a retained (un-cleared) external target, in-document `#details` syncs Source pane
    //    and in-document `#L5` still resolves after the external target was consumed.
    const retainedView = render(() => (
      <MarkdownFileView
        content={content}
        filePath="SPLIT.md"
        totalSize={content.length}
        mode="split"
        navigationTarget={{ fragment: 'top', nonce: 10 }}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(retainedView.container.querySelector(`h1[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Top')
    })

    const detailsLink = retainedView.container.querySelector<HTMLElement>('[data-fragment-link="#details"]')!
    fireEvent.click(detailsLink)
    await waitFor(() => {
      expect(retainedView.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Details')
      expect(queryComposed(retainedView.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('7')
    })

    const lineLink = retainedView.container.querySelector<HTMLElement>('[data-fragment-link="#L5"]')!
    fireEvent.click(lineLink)
    await waitFor(() => {
      const selected = retainedView.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
      expect(selected).toHaveLength(1)
      expect(selected[0]?.textContent).toBe('Line five body.')
      expect(queryComposed(retainedView.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('5')
    })
    retainedView.unmount()

    // 3. An external target carrying a negative nonce is still treated as external and invokes onNavigationConsumed.
    const onConsumedNegative = vi.fn()
    const negativeExternal = render(() => (
      <MarkdownFileView
        content={content}
        filePath="NEG.md"
        totalSize={content.length}
        mode="render"
        navigationTarget={{ fragment: 'details', nonce: -5 }}
        onNavigationConsumed={onConsumedNegative}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(onConsumedNegative).toHaveBeenCalledWith(-5)
      expect(negativeExternal.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Details')
    })
    negativeExternal.unmount()
  })
})

describe('MarkdownFileView floating table of contents', () => {
  it('shows pinned ToC when tall, suppresses when short, survives render-split-render toggles, preserves anchor highlight on Escape, syncs split source line, and hides in source mode', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const encoder = new TextEncoder()
    const docText = [
      '# Overview',
      '',
      'Intro paragraph.',
      '',
      '## Architecture',
      '',
      'Details paragraph.',
      '',
      '## Verification',
      '',
      'Checks paragraph.',
    ].join('\n')
    const content = encoder.encode(docText)
    const [mode, setMode] = createSignal<FileDisplayMode>('render')

    const stubPaneGeometry = async (container: HTMLElement, contentHeight: number, paneWidth = 900) => {
      const scrollPane = container.querySelector<HTMLElement>(`.${markdownContainer}`)
        ?? container.querySelector<HTMLElement>(`.${splitPane}.${splitPaneMarkdown}`)
      expect(scrollPane).not.toBeNull()
      const contentWrapper = scrollPane!.firstElementChild as HTMLElement
      stubElementBox(scrollPane!, { width: paneWidth, height: 600, scrollHeight: contentHeight })
      await stubElementBoxAndResize(contentWrapper, { width: paneWidth, height: contentHeight })
      await stubElementBoxAndResize(scrollPane!, { width: paneWidth, height: 600, scrollHeight: contentHeight })
    }

    try {
      const view = render(() => (
        <MarkdownFileView
          content={content}
          filePath="GUIDE.md"
          totalSize={content.length}
          mode={mode()}
        />
      ))
      await settleWorkerReplies()

      // Short document suppresses ToC completely.
      await stubPaneGeometry(view.container, 80)
      expect(view.queryByTestId('markdown-toc')).toBeNull()

      // Tall document on wide pane shows expanded pinned ToC.
      await stubPaneGeometry(view.container, 1200, 900)
      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
      expect(view.getAllByTestId('markdown-toc-item')).toHaveLength(3)

      // Click second heading to set anchor target; Escape inside expanded ToC minimizes without clearing highlight.
      fireEvent.click(view.getAllByTestId('markdown-toc-item')[1]!)
      expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Architecture')
      const panel = view.getByTestId('markdown-toc-panel')
      panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
      expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Architecture')

      // Re-expand and switch render -> split -> verify split pane keeps splitPaneMarkdown padding outside renderedContentEl and syncs the source line.
      fireEvent.click(view.getByTestId('markdown-toc-restore'))
      setMode('split')
      await settleWorkerReplies()
      const splitScrollPane = view.container.querySelector<HTMLElement>(`.${splitPane}`)!
      expect(splitScrollPane.classList.contains(splitPaneMarkdown)).toBe(true)
      await stubPaneGeometry(view.container, 1200, 900)
      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

      fireEvent.click(view.getAllByTestId('markdown-toc-item')[2]!)
      await waitFor(() => {
        expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('Verification')
        expect(view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)).toHaveLength(0)
        expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('9')
      })

      // Switching split -> render preserves ToC visibility (identity-guarded cleanup does not clobber incoming refs).
      setMode('render')
      await settleWorkerReplies()
      await stubPaneGeometry(view.container, 1200, 900)
      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

      // Source mode hides ToC completely.
      setMode('source')
      await settleWorkerReplies()
      expect(view.queryByTestId('markdown-toc')).toBeNull()

      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })

  it('aligns a source line with the start of the split pane after a table of contents jump', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const docText = ['# Top', '', 'Intro.', '', '## Target', '', 'Body.'].join('\n')
    const content = new TextEncoder().encode(docText)
    try {
      const view = render(() => (
        <MarkdownFileView
          content={content}
          filePath="GUIDE.md"
          totalSize={content.length}
          mode="split"
        />
      ))
      await settleWorkerReplies()

      const splitScrollPane = view.container.querySelector<HTMLElement>(`.${splitPane}.${splitPaneMarkdown}`)!
      const contentWrapper = splitScrollPane.firstElementChild as HTMLElement
      stubElementBox(splitScrollPane, { width: 900, height: 600, scrollHeight: 1200 })
      await stubElementBoxAndResize(contentWrapper, { width: 900, height: 1200 })
      await stubElementBoxAndResize(splitScrollPane, { width: 900, height: 600, scrollHeight: 1200 })

      const sourcePane = view.container.querySelector<HTMLElement>(`.${splitPaneSource}`)!
      Object.defineProperty(sourcePane, 'clientHeight', { value: 600, configurable: true })
      Object.defineProperty(sourcePane, 'scrollHeight', { value: 1400, configurable: true })
      sourcePane.style.overflowY = 'auto'
      sourcePane.getBoundingClientRect = () => new DOMRect(0, 0, 450, 600)
      const styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
        overflowY: el === sourcePane || el === splitScrollPane ? 'auto' : 'visible',
      }) as CSSStyleDeclaration)

      const line5 = queryComposed(sourcePane, '[data-line-num="5"]') as HTMLElement | null
      expect(line5).not.toBeNull()
      line5!.getBoundingClientRect = () => new DOMRect(0, 504, 400, 20)

      fireEvent.click(view.getAllByTestId('markdown-toc-item')[1]!)
      await waitFor(() => {
        expect(sourcePane.scrollTop).toBe(504)
      })
      styleSpy.mockRestore()
      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })

  it('keeps cached local images across mode toggles and revalidates them when the file snapshot refreshes', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = new Uint8Array(pngBytes(20, 10))
    const bytesV2 = new Uint8Array(pngBytes(50, 25))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:mdfile-img-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/chart.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) =>
      create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'chart.png',
          path: req.path ?? '/repo/chart.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/chart.png',
      }),
    )

    const md = '![Chart](./chart.png)'
    const [content, setContent] = createSignal(new TextEncoder().encode(md))
    const [mode, setMode] = createSignal<FileDisplayMode>('render')
    const localCtx = {
      workerId: 'w-1',
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/alice',
      flavor: 'posix' as const,
      onActivate: () => {},
    }

    try {
      const view = render(() => (
        <MarkdownLocalLinkProvider value={localCtx}>
          <MarkdownFileView
            content={content()}
            filePath="/repo/README.md"
            totalSize={content().length}
            mode={mode()}
          />
        </MarkdownLocalLinkProvider>
      ))
      await settleWorkerReplies()

      await waitFor(() => {
        expect(view.container.querySelector('img')?.getAttribute('src')).toBe('blob:mdfile-img-1')
      })
      expect(readFileSpy).toHaveBeenCalledTimes(1)
      expect(statFileSpy).not.toHaveBeenCalled()

      // Toggling render -> split keeps the same imageScope and hits cache synchronously with zero RPCs.
      setMode('split')
      await settleWorkerReplies()
      expect(view.container.querySelector('img')?.getAttribute('src')).toBe('blob:mdfile-img-1')
      expect(readFileSpy).toHaveBeenCalledTimes(1)
      expect(statFileSpy).not.toHaveBeenCalled()

      // Overwriting the image and refreshing the Markdown snapshot revalidates and loads v2.
      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:02:00.000000000Z',
      }
      setContent(new TextEncoder().encode(md))
      await settleWorkerReplies()

      await waitFor(() => {
        expect(view.container.querySelector('img')?.getAttribute('src')).toBe('blob:mdfile-img-2')
      })
      expect(statFileSpy).toHaveBeenCalledTimes(1)
      expect(readFileSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
    }
  })

  it('revalidates embedded local images silently in place on tab and document visibility re-entry without changing Markdown bytes', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = new Uint8Array(pngBytes(16, 16))
    const bytesV2 = new Uint8Array(pngBytes(48, 32))
    const bytesV3 = new Uint8Array(pngBytes(64, 48))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:mdfile-vis-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/chart.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    let statGate: ReturnType<typeof deferred<void>> | null = null
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) => {
      if (statGate)
        await statGate.promise
      return create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'chart.png',
          path: req.path ?? '/repo/chart.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/chart.png',
      })
    })

    const content = new TextEncoder().encode('![Chart](./chart.png)')
    const [visible, setVisible] = createSignal(true)
    const localCtx = {
      workerId: 'w-1',
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/alice',
      flavor: 'posix' as const,
      onActivate: () => {},
    }
    const visibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState')

    try {
      const view = render(() => (
        <MarkdownLocalLinkProvider value={localCtx}>
          <MarkdownFileView
            content={content}
            filePath="/repo/README.md"
            totalSize={content.length}
            mode="render"
            visible={visible()}
          />
        </MarkdownLocalLinkProvider>
      ))
      await settleWorkerReplies()

      const initialImg = await waitFor(() => {
        const img = view.container.querySelector('img')
        expect(img?.getAttribute('src')).toBe('blob:mdfile-vis-1')
        return img!
      })
      expect(readFileSpy).toHaveBeenCalledTimes(1)
      expect(statFileSpy).toHaveBeenCalledTimes(0)

      // Overwrite the image on disk without changing the .md bytes, then hide and re-show the tab.
      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:01:00.000000000Z',
      }
      statGate = deferred<void>()
      setVisible(false)
      setVisible(true)

      // While statFile is in flight, the previous <img> stays mounted (no fallback flash).
      await waitFor(() => expect(statFileSpy).toHaveBeenCalledTimes(1))
      expect(view.container.querySelector('img')).toBe(initialImg)
      expect(view.container.querySelector('img')?.getAttribute('src')).toBe('blob:mdfile-vis-1')

      statGate.resolve()
      statGate = null
      const v2Img = await waitFor(() => {
        const img = view.container.querySelector('img')
        expect(img?.getAttribute('src')).toBe('blob:mdfile-vis-2')
        return img!
      })
      expect(readFileSpy).toHaveBeenCalledTimes(2)

      // Re-entering visibility when the image did not change reuses the exact <img> DOM node with zero readFile.
      setVisible(false)
      setVisible(true)
      await waitFor(() => expect(statFileSpy).toHaveBeenCalledTimes(2))
      await settleWorkerReplies()
      expect(view.container.querySelector('img')).toBe(v2Img)
      expect(readFileSpy).toHaveBeenCalledTimes(2)

      // Document visibility re-entry also revalidates silently in place.
      current = {
        bytes: bytesV3,
        modTime: '2026-12-27T13:02:00.000000000Z',
      }
      Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))

      await waitFor(() => expect(view.container.querySelector('img')?.getAttribute('src')).toBe('blob:mdfile-vis-3'))
      expect(statFileSpy).toHaveBeenCalledTimes(3)
      expect(readFileSpy).toHaveBeenCalledTimes(3)
    }
    finally {
      if (visibilityDescriptor)
        Object.defineProperty(document, 'visibilityState', visibilityDescriptor)
      else
        Reflect.deleteProperty(document, 'visibilityState')
      document.dispatchEvent(new Event('visibilitychange'))
      _resetLocalMarkdownImageCacheForTest()
    }
  })

  it('forwards Markdown TOC heading clicks to onAnchorJump', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const onAnchorJump = vi.fn()
    const md = '# Intro\n\nSome content\n\n## Details\n\nMore content\n'
    const bytes = new TextEncoder().encode(md)
    try {
      const view = render(() => (
        <MarkdownFileView
          content={bytes}
          totalSize={bytes.length}
          mode="render"
          filePath="/repo/readme.md"
          onAnchorJump={onAnchorJump}
        />
      ))
      await settleWorkerReplies()
      const scrollPane = view.container.querySelector<HTMLElement>(`.${markdownContainer}`)!
      const contentWrapper = scrollPane.firstElementChild as HTMLElement
      stubElementBox(scrollPane, { width: 900, height: 600, scrollHeight: 1200 })
      await stubElementBoxAndResize(contentWrapper, { width: 900, height: 1200 })
      await stubElementBoxAndResize(scrollPane, { width: 900, height: 600, scrollHeight: 1200 })

      const headingButton = view.getAllByTestId('markdown-toc-item').find(b => b.textContent?.includes('Details'))
      expect(headingButton).toBeTruthy()
      fireEvent.click(headingButton!)
      expect(onAnchorJump).toHaveBeenCalledWith('details')
      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })
})
