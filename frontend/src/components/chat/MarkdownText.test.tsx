import type { RenderReadinessScope } from './renderReadiness'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createEffect, createRoot, createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { dismissActiveTooltip, HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { ReadFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { MAX_FILE_IMAGE_BYTES } from '~/lib/imageBlocks'
import {
  FRAGMENT_LINK_ATTRIBUTE,
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
} from '~/lib/linkFragments'
import {
  LOCAL_IMAGE_ATTRIBUTE,
  LOCAL_IMAGE_CLICKABLE_ATTRIBUTE,
  LOCAL_IMAGE_ERROR_CLASS,
  LOCAL_IMAGE_FALLBACK_CLASS,
  LOCAL_LINK_ATTRIBUTE,
  LOCAL_LINKS_ACTIVE_ATTRIBUTE,
} from '~/lib/localLinks'
import { _resetLocalMarkdownImageCacheForTest, acquireLocalMarkdownImage, clearLocalMarkdownImageCache } from '~/lib/localMarkdownImages'
import { plainRenderedMarkdown } from '~/lib/markdownSegments'
import { _resetMarkdownCache, getCachedMarkdownDocument, requestMarkdownDocument } from '~/lib/renderMarkdown'
import { syntaxPairFor } from '~/lib/syntaxThemes'
import { setSyntaxTheme } from '~/lib/syntaxThemeStore'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import { deferred } from '~/test-support/async'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { pngBytes } from '~/test-support/imageBytes'
import { fillMarkdownRenderGate } from '~/test-support/markdownRenderGate'
import { makeLocalLinkContext } from '~/test-support/markdownTestHelpers'
import { createMessageUiState } from './chatMessageUiState'
import { markdownContent, markdownHtmlSegment, markdownLinkIconClass } from './markdownEditor/markdownContent.css'
import { MARKDOWN_LINK_ICON_ATTRIBUTE } from './markdownLinkIcons'
import { MarkdownLocalLinkProvider } from './markdownLocalLinks'
import { markdownCacheNamespace } from './markdownRendering'
import { MarkdownPrefetch, MarkdownText } from './MarkdownText'
import { createMessageRenderCacheStore, getCachedRenderValueForString } from './messageRenderCache'
import { withBlockKeyScope } from './renderContext'
import { createRenderReadinessScope, READINESS_REQUEST_LIMIT_MS } from './renderReadiness'
import { SKELETON_LINE_PITCH_PX } from './widgets/ChatRowSkeleton'

// Every body renders in the real Markdown worker, which the stand-in Worker runs
// (see ~/test-support/fakeWorker). A test that needs a body to wait holds the
// replies of that worker.

/** A body whose HTML depends on the syntax theme. */
const CODE_BODY = '```ts\nconst answer = 42\n```'

/** The rendered document of `**x**`, as the Markdown worker renders it. */
const X_DOC = plainRenderedMarkdown('<p><strong>x</strong></p>')

/** Hold the replies of the Markdown worker, so that each body waits until the test releases them. */
function holdMarkdownRenders() {
  return holdWorkerReplies('lib/markdownWorker.ts')
}

/** The text of each render that reaches the Markdown worker from now on. */
function recordRenderRequests(): () => string[] {
  const requests = recordWorkerRequests('lib/markdownWorker.ts')
  return () => requests.map(request => request.text)
}

/**
 * Change the syntax theme. Like every theme change, it empties the HTML caches,
 * renders each body that reads them again, and moves the namespace of the row
 * cache.
 */
async function changeSyntaxTheme(): Promise<void> {
  await setSyntaxTheme({
    pair: syntaxPairFor('nord'),
    variant: { id: 'nord-light', polarity: 'light' },
  })
}

beforeEach(() => {
  _resetMarkdownCache()
})

afterEach(async () => {
  // The theme is module state, so put the theme of the file back for the next test.
  await setSyntaxTheme({
    pair: syntaxPairFor(DEFAULT_THEME_ID),
    variant: { id: 'default-light', polarity: 'light' },
  })
})

describe('MarkdownText', () => {
  it('shows a skeleton, not the source, while the worker renders the body', async () => {
    holdMarkdownRenders()
    const { container } = render(() => <MarkdownText text={'# Heading\n\nbody'} />)
    await settleWorkerReplies()

    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeInTheDocument()
    expect(container.textContent).not.toContain('Heading')
    expect(container.querySelector(`.${markdownContent}`)).toBeNull()
  })

  it('replaces the skeleton with the rendered HTML when it lands', async () => {
    const hold = holdMarkdownRenders()
    const { container } = render(() => <MarkdownText text="# Heading" />)
    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeInTheDocument()

    await hold.release()

    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeNull()
    expect(container.querySelector(`.${markdownContent} h1`)?.textContent).toBe('Heading')
  })

  it('renders a body of any size as Markdown, with no plain-text display', async () => {
    const paragraph = 'paragraph '.repeat(20_000)
    const text = `# Large\n\n${paragraph}`
    const requested = recordRenderRequests()
    const { container } = render(() => <MarkdownText text={text} />)
    await settleWorkerReplies()

    expect(requested()).toEqual([text])
    expect(container.querySelector('h1')?.textContent).toBe('Large')
    // The whole body renders: Markdown drops only the trailing space.
    expect(container.querySelector('p')?.textContent).toBe(paragraph.trimEnd())
    expect(container.textContent).not.toContain('plain-text display')
    expect(container.textContent).not.toContain('Display limited')
  })

  it('applies the caller class and the output marker to the body element', async () => {
    const { container } = render(() => <MarkdownText text="output" class="tool-body" outputPreview />)
    await settleWorkerReplies()

    const body = container.firstElementChild as HTMLElement
    expect(body.className).toBe('tool-body')
    expect(body.getAttribute('data-tool-output-preview')).toBe('')
    expect(body.innerHTML).toBe('<p>output</p>')
  })

  it('puts no output marker on a pending body, so a reader never takes the skeleton for output', async () => {
    holdMarkdownRenders()
    const { container } = render(() => <MarkdownText text="output" outputPreview />)
    await settleWorkerReplies()

    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeInTheDocument()
    expect(container.querySelector('[data-tool-output-preview]')).toBeNull()
  })

  it.each([
    ['one line', 'single', 1],
    ['three lines', 'a\nb\nc', 3],
    ['six lines', 'a\nb\nc\nd\ne\nf', 6],
    [
      'more than six lines',
      Array.from({ length: 40 }, (_, i) => `line ${i}`).join('\n'),
      6,
    ],
    ['an empty last line', 'a\n', 2],
  ])('sizes the skeleton of %s by its source lines, up to six', (_label, text, lines) => {
    holdMarkdownRenders()
    const { container } = render(() => <MarkdownText text={text} />)
    const skeleton = container.querySelector('[data-testid="markdown-pending"]') as HTMLElement
    expect(skeleton.style.height).toBe(`${lines * SKELETON_LINE_PITCH_PX}px`)
  })

  it('keeps the HTML it showed while the same text renders again with no render cache', async () => {
    // A theme change empties the caches; a body with no row cache -- the file
    // viewer -- must keep its old colours, not turn into a skeleton.
    const [text, setText] = createSignal(CODE_BODY)
    const { container } = render(() => <MarkdownText text={text()} />)
    await settleWorkerReplies()
    const body = () => container.querySelector(`.${markdownContent}`)
    const oldThemeHtml = body()?.innerHTML
    expect(body()?.textContent).toContain('const answer = 42')

    const hold = holdMarkdownRenders()
    await changeSyntaxTheme()
    await settleWorkerReplies()
    // The body renders again under the new theme, and its render waits.
    expect(hold.pending()).toBe(1)
    expect(body()?.innerHTML).toBe(oldThemeHtml)
    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeNull()

    await hold.release()
    expect(body()?.innerHTML).not.toBe(oldThemeHtml)
    expect(body()?.textContent).toContain('const answer = 42')

    // A DIFFERENT text never shows the old HTML.
    holdMarkdownRenders()
    setText('# Different')
    expect(body()).toBeNull()
    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeInTheDocument()
  })

  it('reports pending to the row readiness scope until the HTML lands', async () => {
    const { readiness, dispose } = createRoot(disposeRoot => ({
      readiness: createRenderReadinessScope(),
      dispose: disposeRoot,
    }))
    const hold = holdMarkdownRenders()
    render(() => <MarkdownText text="**x**" context={{ readiness }} />)

    expect(readiness.pending()).toBe(true)
    await hold.release()
    expect(readiness.pending()).toBe(false)
    dispose()
  })

  it('draws nothing while pending inside a chat row, whose own skeleton covers it', async () => {
    // The scope lives in a root of its own; the DOM is asserted outside that root,
    // because a root's callback defers DOM updates until it returns.
    const { readiness, dispose } = createRoot(disposeRoot => ({
      readiness: createRenderReadinessScope(),
      dispose: disposeRoot,
    }))
    const hold = holdMarkdownRenders()
    const { container } = render(() => <MarkdownText text={'# Heading\n\nbody'} context={{ readiness }} />)

    expect(container.childNodes).toHaveLength(0)
    await hold.release()
    expect(container.querySelector('h1')?.textContent).toBe('Heading')
    dispose()
  })

  it('stops holding the row when the body unmounts while still pending', () => {
    let readiness: RenderReadinessScope | undefined
    const disposeRoot = createRoot((dispose) => {
      readiness = createRenderReadinessScope()
      return dispose
    })
    holdMarkdownRenders()
    const [mounted, setMounted] = createSignal(true)
    render(() => (
      <Show when={mounted()}>
        <MarkdownText text="**x**" context={{ readiness: readiness! }} />
      </Show>
    ))
    expect(readiness!.pending()).toBe(true)

    setMounted(false)
    expect(readiness!.pending()).toBe(false)
    disposeRoot()
  })

  it('renders an already-cached body at once and never reports pending', async () => {
    requestMarkdownDocument('cached')
    await settleWorkerReplies()
    createRoot((dispose) => {
      const readiness = createRenderReadinessScope()
      const renderCache = createMessageRenderCacheStore().forRow('row:cached')
      const { container } = render(() => <MarkdownText text="cached" context={{ readiness, renderCache }} />)

      expect(container.textContent).toBe('cached')
      expect(readiness.pending()).toBe(false)
      dispose()
    })
  })

  it('renders an empty body at once, and never asks the worker or reports pending', () => {
    const requested = recordRenderRequests()
    createRoot((dispose) => {
      const readiness = createRenderReadinessScope()
      const { container } = render(() => <MarkdownText text="" context={{ readiness }} />)

      const body = container.querySelector(`.${markdownContent}`)
      expect(body).not.toBeNull()
      expect(body?.childNodes).toHaveLength(0)
      expect(readiness.pending()).toBe(false)
      dispose()
    })
    expect(requested()).toEqual([])
  })

  it('looks up the row cache once while it waits for the worker, however often other bodies complete', async () => {
    // Each lookup hashes the whole text, and a pending body reads the worker again
    // at each completion of any other body. The other bodies reach the worker
    // first, so each of their replies lands while this body waits.
    const hold = holdMarkdownRenders()
    const others = Array.from({ length: 5 }, (_, index) => `Another body ${index + 1}.`)
    for (const text of others)
      requestMarkdownDocument(text)
    const renderCache = createMessageRenderCacheStore().forRow('row:pending')
    const lookup = vi.spyOn(renderCache, 'get')
    const { container } = render(() => <MarkdownText text="**x**" context={{ renderCache }} />)
    expect(lookup).toHaveBeenCalledTimes(1)

    for (let completion = 1; completion <= others.length; completion++)
      await hold.releaseNext()
    for (const text of others)
      expect(getCachedMarkdownDocument(text)).toEqual(plainRenderedMarkdown(`<p>${text}</p>`))
    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeInTheDocument()
    expect(lookup).toHaveBeenCalledTimes(1)

    // The body still lands, and the row keeps its rendered document for the next mount.
    await hold.release()
    expect(container.querySelector('p')?.textContent).toBe('x')
    expect(getCachedRenderValueForString(
      { renderCache },
      markdownCacheNamespace(),
      '**x**',
    )).toEqual(X_DOC)
  })

  it('serves the row cache to a new mount without asking the worker', async () => {
    const renderCache = createMessageRenderCacheStore().forRow('row:remount')
    const first = render(() => <MarkdownText text="**x**" context={{ renderCache }} />)
    await settleWorkerReplies()
    expect(first.container.querySelector('p')?.textContent).toBe('x')
    first.unmount()

    // The shared cache forgets the body, so only the row cache holds it.
    _resetMarkdownCache()
    const requested = recordRenderRequests()
    const second = render(() => <MarkdownText text="**x**" context={{ renderCache }} />)
    expect(second.container.querySelector('p')?.textContent).toBe('x')
    expect(requested()).toEqual([])
  })

  it('looks up the row cache again under a new syntax theme', async () => {
    const renderCache = createMessageRenderCacheStore().forRow('row:theme')
    const { container } = render(() => <MarkdownText text={CODE_BODY} context={{ renderCache }} />)
    await settleWorkerReplies()
    const body = () => container.querySelector(`.${markdownContent}`)
    const oldThemeHtml = body()?.innerHTML
    const lookup = vi.spyOn(renderCache, 'get')

    const hold = holdMarkdownRenders()
    await changeSyntaxTheme()
    await settleWorkerReplies()
    expect(lookup).toHaveBeenCalledTimes(1)
    // The old colours stay while the new theme renders.
    expect(body()?.innerHTML).toBe(oldThemeHtml)

    await hold.release()
    expect(body()?.innerHTML).not.toBe(oldThemeHtml)
    expect(body()?.textContent).toContain('const answer = 42')
    expect(lookup).toHaveBeenCalledTimes(1)
  })
})

describe('MarkdownPrefetch', () => {
  it('renders nothing and starts a low-priority render of its text', async () => {
    const gate = fillMarkdownRenderGate()
    const { container } = render(() => <MarkdownPrefetch text="collapsed body" />)
    requestMarkdownDocument('A visible body.')

    expect(container.childNodes).toHaveLength(0)
    // The worker receives the prefetch after a body that a reader needs now.
    expect(await gate.release()).toEqual(['A visible body.', 'collapsed body'])
    expect(getCachedMarkdownDocument('collapsed body')).toEqual(plainRenderedMarkdown('<p>collapsed body</p>'))
  })

  it('prefetches the new text when the text changes', () => {
    const requested = recordRenderRequests()
    const [text, setText] = createSignal('first')
    render(() => <MarkdownPrefetch text={text()} />)
    setText('second')

    expect(requested()).toEqual(['first', 'second'])
  })

  it('prefetches the text again after a syntax theme change empties the HTML cache', async () => {
    const requested = recordRenderRequests()
    render(() => <MarkdownPrefetch text="collapsed body" />)
    await settleWorkerReplies()

    await changeSyntaxTheme()
    await settleWorkerReplies()

    expect(requested()).toEqual(['collapsed body', 'collapsed body'])
    expect(getCachedMarkdownDocument('collapsed body')).toEqual(plainRenderedMarkdown('<p>collapsed body</p>'))
  })

  it('prefetches in the visible copy of a row', () => {
    const requested = recordRenderRequests()
    render(() => <MarkdownPrefetch text="collapsed body" context={{ premeasureMode: false }} />)

    expect(requested()).toEqual(['collapsed body'])
  })

  it('prefetches nothing in the hidden premeasure copy of a row, which the reader cannot expand', async () => {
    const requested = recordRenderRequests()
    render(() => <MarkdownPrefetch text="collapsed body" context={{ premeasureMode: true }} />)
    await changeSyntaxTheme()
    await settleWorkerReplies()

    expect(requested()).toEqual([])
    expect(getCachedMarkdownDocument('collapsed body')).toBeUndefined()
  })
})

/** Minimal valid PNG bytes with 24x12 IHDR dimensions. */
function makePngBytes(width = 24, height = 12): Uint8Array {
  const bytes = new Uint8Array(64)
  bytes.set(pngBytes(width, height), 0)
  return bytes
}

function makeReadFileResponse(bytes: Uint8Array, totalSize?: bigint) {
  return create(ReadFileResponseSchema, {
    content: bytes,
    totalSize: totalSize ?? BigInt(bytes.length),
  })
}

describe('MarkdownText local links and images', () => {
  let blobCounter = 0
  let readFileSpy: ReturnType<typeof vi.spyOn>
  let createObjectUrlSpy: ReturnType<typeof vi.spyOn>
  let revokeObjectUrlSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    blobCounter = 0
    _resetLocalMarkdownImageCacheForTest()
    createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:test-local-img-${++blobCounter}`)
    revokeObjectUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    readFileSpy = vi.spyOn(workerFile, 'readFile').mockResolvedValue(makeReadFileResponse(makePngBytes()))
  })

  afterEach(() => {
    dismissActiveTooltip()
    _resetLocalMarkdownImageCacheForTest()
    window.getSelection()?.removeAllRanges()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('keeps local links and local images inert without a provider or with an empty workerId', async () => {
    const onActivate = vi.fn()
    const first = render(() => <MarkdownText text="[Guide](./guide.md) ![Diagram](./arch.png)" />)
    await settleWorkerReplies()

    const bodyNoProvider = first.container.querySelector(`.${markdownContent}`) as HTMLElement
    expect(bodyNoProvider.hasAttribute(LOCAL_LINKS_ACTIVE_ATTRIBUTE)).toBe(false)
    const link = bodyNoProvider.querySelector(`[${LOCAL_LINK_ATTRIBUTE}]`) as HTMLElement
    expect(link.getAttribute('role')).toBeNull()
    expect(link.getAttribute('tabindex')).toBeNull()
    fireEvent.click(link)
    expect(readFileSpy).not.toHaveBeenCalled()
    expect(bodyNoProvider.querySelector('img')).toBeNull()
    expect(bodyNoProvider.querySelector(`.${LOCAL_IMAGE_FALLBACK_CLASS}`)?.textContent).toBe('Diagram')
    first.unmount()

    const emptyWorkerCtx = makeLocalLinkContext({ workerId: '', onActivate })
    const second = render(() => (
      <MarkdownLocalLinkProvider value={emptyWorkerCtx}>
        <MarkdownText text="[Guide](./guide.md) ![Diagram](./arch.png)" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    const bodyEmpty = second.container.querySelector(`.${markdownContent}`) as HTMLElement
    expect(bodyEmpty.hasAttribute(LOCAL_LINKS_ACTIVE_ATTRIBUTE)).toBe(false)
    const linkEmpty = bodyEmpty.querySelector(`[${LOCAL_LINK_ATTRIBUTE}]`) as HTMLElement
    expect(linkEmpty.getAttribute('role')).toBeNull()
    expect(linkEmpty.getAttribute('tabindex')).toBeNull()
    fireEvent.click(linkEmpty)
    expect(onActivate).not.toHaveBeenCalled()
    expect(readFileSpy).not.toHaveBeenCalled()
  })

  it('activates local links on primary click, Enter, and Space while ignoring blocked inputs and selections', async () => {
    const onActivate = vi.fn()
    const ctx = makeLocalLinkContext({ onActivate })
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text="Before [Open `guide`](./guide.md) after" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    expect(body.hasAttribute(LOCAL_LINKS_ACTIVE_ATTRIBUTE)).toBe(true)
    const link = body.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./guide.md"]`) as HTMLElement
    expect(link.getAttribute('role')).toBe('button')
    expect(link.getAttribute('tabindex')).toBe('0')

    // Primary click on nested `<code>` activates the enclosing local link.
    fireEvent.click(link.querySelector('code')!)
    expect(onActivate).toHaveBeenCalledTimes(1)
    expect(onActivate).toHaveBeenLastCalledWith('./guide.md')

    // Enter and Space prevent default and stop propagation.
    const parentKeySpy = vi.fn()
    container.addEventListener('keydown', parentKeySpy)

    const enterEv = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    link.dispatchEvent(enterEv)
    expect(enterEv.defaultPrevented).toBe(true)
    expect(parentKeySpy).not.toHaveBeenCalled()
    expect(onActivate).toHaveBeenCalledTimes(2)

    const spaceEv = new KeyboardEvent('keydown', { key: ' ', bubbles: true, cancelable: true })
    link.dispatchEvent(spaceEv)
    expect(spaceEv.defaultPrevented).toBe(true)
    expect(parentKeySpy).not.toHaveBeenCalled()
    expect(onActivate).toHaveBeenCalledTimes(3)
    container.removeEventListener('keydown', parentKeySpy)

    // Ignored clicks: non-primary button and defaultPrevented.
    fireEvent.click(link, { button: 1 })
    const preventedClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    preventedClick.preventDefault()
    link.dispatchEvent(preventedClick)
    expect(onActivate).toHaveBeenCalledTimes(3)

    // Ignored keydowns: repeat, modifiers, and Shift+Space.
    fireEvent.keyDown(link, { key: 'Enter', repeat: true })
    fireEvent.keyDown(link, { key: 'Enter', ctrlKey: true })
    fireEvent.keyDown(link, { key: 'Enter', metaKey: true })
    fireEvent.keyDown(link, { key: 'Enter', altKey: true })
    fireEvent.keyDown(link, { key: ' ', shiftKey: true })
    expect(onActivate).toHaveBeenCalledTimes(3)

    // Ignored click when a non-collapsed text selection anchors or focuses inside the body.
    const p = body.querySelector('p')!
    const beforeOutside = document.createElement('span')
    beforeOutside.textContent = 'before text'
    document.body.prepend(beforeOutside)
    const afterOutside = document.createElement('span')
    afterOutside.textContent = 'after text'
    document.body.appendChild(afterOutside)
    try {
      // Cross-element selection ending inside the body (focusNode inside, anchorNode outside).
      const sel = window.getSelection()!
      const intoBody = document.createRange()
      intoBody.setStart(beforeOutside.firstChild!, 0)
      intoBody.setEnd(p.firstChild!, 4)
      sel.removeAllRanges()
      sel.addRange(intoBody)
      expect(sel.isCollapsed).toBe(false)
      fireEvent.click(link)
      expect(onActivate).toHaveBeenCalledTimes(3)

      // Cross-element selection starting inside the body (anchorNode inside, focusNode outside).
      const outOfBody = document.createRange()
      outOfBody.setStart(p.firstChild!, 0)
      outOfBody.setEnd(afterOutside.firstChild!, 5)
      sel.removeAllRanges()
      sel.addRange(outOfBody)
      expect(sel.isCollapsed).toBe(false)
      fireEvent.click(link)
      expect(onActivate).toHaveBeenCalledTimes(3)
    }
    finally {
      window.getSelection()?.removeAllRanges()
      beforeOutside.remove()
      afterOutside.remove()
    }
  })

  it('delegates hover and focus tooltips with HIDE_DELAY_MS, ignores touch and child transitions, and dismisses on click', async () => {
    const onActivate = vi.fn()
    const ctx = makeLocalLinkContext({ onActivate })
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text="See [`app.ts` **entry**](./app.ts:42)" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    const link = body.querySelector(`[${LOCAL_LINK_ATTRIBUTE}]`) as HTMLElement
    const code = link.querySelector('code') as HTMLElement
    const strong = link.querySelector('strong') as HTMLElement
    expect(link.hasAttribute('title')).toBe(false)

    // Touch pointerover does not open a tooltip.
    link.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'touch' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Mouse pointerover opens tooltip after SHOW_DELAY_MS without resetting when moving across nested children.
    link.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS / 2)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    code.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: strong }))
    strong.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: code }))
    vi.advanceTimersByTime(SHOW_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')

    // Moving across child nodes inside the same link keeps the visible tooltip open.
    code.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: strong }))
    strong.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: code }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')

    // Leaving the link preserves the tooltip across HIDE_DELAY_MS; returning keeps it open without SHOW_DELAY_MS.
    link.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')
    link.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')

    // Focus keeps tooltip open even after pointer leaves.
    fireEvent.focusIn(link)
    link.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')

    // Clicking dismisses the tooltip immediately, and inner child transitions do not re-arm it.
    fireEvent.click(link)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(onActivate).toHaveBeenCalledWith('./app.ts:42')
    code.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: strong }))
    strong.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: code }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Keyboard focusIn opens the tooltip from a closed state after SHOW_DELAY_MS, ignores
    // intra-element focusOut to a child, and closes after HIDE_DELAY_MS on focusOut outside.
    fireEvent.focusIn(link)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')
    link.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: code }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/app.ts')
    link.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('hydrates standalone local images into clickable inline images and keeps linked images non-clickable', async () => {
    const onActivate = vi.fn()
    const ctx = makeLocalLinkContext({ onActivate })
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text="![Solo](./solo.png) [![External](./ext.png)](https://example.com) [![Local](./loc.png)](./doc.md)" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelectorAll('img')).toHaveLength(3)
    })

    const soloSpan = container.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}="./solo.png"]`) as HTMLElement
    expect(soloSpan.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)).toBe(true)
    expect(soloSpan.getAttribute('role')).toBe('button')
    expect(soloSpan.getAttribute('tabindex')).toBe('0')
    const soloImg = soloSpan.querySelector('img') as HTMLImageElement
    expect(soloImg.getAttribute('src')).toMatch(/^blob:test-local-img-/u)
    expect(soloImg.getAttribute('alt')).toBe('Solo')
    expect(soloImg.getAttribute('width')).toBe('24')
    expect(soloImg.getAttribute('height')).toBe('12')

    fireEvent.click(soloImg)
    expect(onActivate).toHaveBeenLastCalledWith('./solo.png')
    fireEvent.keyDown(soloSpan, { key: 'Enter' })
    expect(onActivate).toHaveBeenCalledTimes(2)
    fireEvent.keyDown(soloSpan, { key: ' ' })
    expect(onActivate).toHaveBeenCalledTimes(3)

    // Hovering standalone image opens tooltip with resolved path.
    vi.useFakeTimers()
    soloSpan.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/solo.png')
    vi.useRealTimers()

    // Image inside external <a> has no local-image clickable attributes and does not trigger local onActivate.
    const extSpan = container.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}="./ext.png"]`) as HTMLElement
    expect(extSpan.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)).toBe(false)
    expect(extSpan.getAttribute('role')).toBeNull()
    expect(extSpan.getAttribute('tabindex')).toBeNull()
    const extAnchor = extSpan.closest('a') as HTMLAnchorElement
    extAnchor.addEventListener('click', e => e.preventDefault())
    fireEvent.click(extSpan.querySelector('img')!)
    expect(onActivate).toHaveBeenCalledTimes(3)

    // Image inside local link delegates clicks to the enclosing local link.
    const locSpan = container.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}="./loc.png"]`) as HTMLElement
    expect(locSpan.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)).toBe(false)
    expect(locSpan.getAttribute('role')).toBeNull()
    fireEvent.click(locSpan.querySelector('img')!)
    expect(onActivate).toHaveBeenCalledTimes(4)
    expect(onActivate).toHaveBeenLastCalledWith('./doc.md')
  })

  it('applies explicit width and height attributes from raw HTML local <img> tags when hydrating and premeasuring', async () => {
    const ctx = makeLocalLinkContext()
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text='<img src="./solo.png" alt="Sized" width="240" height="120"> <img src="./ext.png" alt="WidthOnly" width="120"> <img src="./loc.png" alt="HeightOnly" height="60">' />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelectorAll('img')).toHaveLength(3)
    })

    const imgs = container.querySelectorAll('img')
    const both = imgs[0]!
    expect(both.getAttribute('alt')).toBe('Sized')
    expect(both.getAttribute('width')).toBe('240')
    expect(both.getAttribute('height')).toBe('120')
    expect(both.style.width).toBe('240px')
    expect(both.style.height).toBe('120px')

    const widthOnly = imgs[1]!
    expect(widthOnly.getAttribute('width')).toBe('120')
    expect(widthOnly.style.width).toBe('120px')
    expect(widthOnly.style.height).toBe('')

    const heightOnly = imgs[2]!
    expect(heightOnly.getAttribute('height')).toBe('60')
    expect(heightOnly.style.width).toBe('')
    expect(heightOnly.style.height).toBe('60px')

    // Premeasure mode scales single-dimension explicit sizes proportionally against probed 24x12 dimensions.
    readFileSpy.mockResolvedValue(makeReadFileResponse(makePngBytes(24, 12)))
    const preMd = '<img src="./p-width.png" width="100"> <img src="./p-height.png" height="30"> <img src="./p-both.png" width="80" height="50">'
    requestMarkdownDocument(preMd)
    await settleWorkerReplies()

    const preView = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text={preMd} context={{ premeasureMode: true }} />
      </MarkdownLocalLinkProvider>
    ))
    await waitFor(() => {
      expect(preView.container.querySelectorAll('[data-local-image-premeasure-box]')).toHaveLength(3)
    })
    const boxes = preView.container.querySelectorAll<HTMLElement>('[data-local-image-premeasure-box]')
    expect(boxes[0]!.style.width).toBe('100px')
    expect(boxes[0]!.style.aspectRatio).toBe('100 / 50')
    expect(boxes[1]!.style.width).toBe('60px')
    expect(boxes[1]!.style.aspectRatio).toBe('60 / 30')
    expect(boxes[2]!.style.width).toBe('80px')
    expect(boxes[2]!.style.aspectRatio).toBe('80 / 50')
  })

  it('hydrates an already-cached local image synchronously without reporting readiness pending', async () => {
    const ctx = makeLocalLinkContext()
    const pre = await acquireLocalMarkdownImage({
      workerId: ctx.workerId,
      rawSrc: './cached.png',
      baseDir: ctx.baseDir,
      workingDir: ctx.workingDir,
      homeDir: ctx.homeDir,
      flavor: ctx.flavor,
    })
    expect(pre.result.kind).toBe('ok')
    pre.release()

    readFileSpy.mockClear()
    requestMarkdownDocument('![Cached](./cached.png)')
    await settleWorkerReplies()

    let everPending = false
    let readiness!: RenderReadinessScope
    const disposeRoot = createRoot((dispose) => {
      readiness = createRenderReadinessScope()
      createEffect(() => {
        if (readiness.pending())
          everPending = true
      })
      return dispose
    })
    try {
      const { container } = render(() => (
        <MarkdownLocalLinkProvider value={ctx}>
          <MarkdownText text="![Cached](./cached.png)" context={{ readiness }} />
        </MarkdownLocalLinkProvider>
      ))
      expect(readiness.pending()).toBe(false)
      expect(everPending).toBe(false)
      expect(container.querySelector('img')?.getAttribute('src')).toMatch(/^blob:test-local-img-/u)
      expect(readFileSpy).not.toHaveBeenCalled()
    }
    finally {
      disposeRoot()
    }
  })

  it('shows fallback label and error reason when a local image is oversized or unreadable', async () => {
    readFileSpy.mockResolvedValue(
      makeReadFileResponse(new Uint8Array(0), BigInt(MAX_FILE_IMAGE_BYTES + 1)),
    )
    const ctx = makeLocalLinkContext()
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text="![Huge diagram](./huge.png)" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelector(`.${LOCAL_IMAGE_ERROR_CLASS}`)).not.toBeNull()
    })
    expect(container.querySelector(`.${LOCAL_IMAGE_FALLBACK_CLASS}`)?.textContent).toBe('Huge diagram')
    expect(container.querySelector(`.${LOCAL_IMAGE_ERROR_CLASS}`)?.textContent).toContain('too large')
    expect(container.querySelector('img')).toBeNull()
  })

  it('restores inert links and fallback images and dismisses tooltips when workerId deactivates', async () => {
    readFileSpy.mockImplementation(async (_workerId: string, req: { path?: string }) => {
      if (req.path?.endsWith('broken.png'))
        return makeReadFileResponse(new Uint8Array(), 0n)
      return makeReadFileResponse(makePngBytes())
    })

    const [workerId, setWorkerId] = createSignal('w-1')
    const ctx = makeLocalLinkContext({
      get workerId() { return workerId() },
    })
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text="[Note](./note.md) ![Chart](./chart.png) ![Broken](./broken.png)" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()
    const chartSpan = container.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}="./chart.png"]`) as HTMLElement
    const brokenSpan = container.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}="./broken.png"]`) as HTMLElement
    await waitFor(() => {
      expect(chartSpan.querySelector('img')).not.toBeNull()
      expect(brokenSpan.querySelector(`.${LOCAL_IMAGE_ERROR_CLASS}`)).not.toBeNull()
    })

    vi.useFakeTimers()
    const link = container.querySelector(`[${LOCAL_LINK_ATTRIBUTE}]`) as HTMLElement
    link.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/note.md')

    setWorkerId('')

    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    expect(body.hasAttribute(LOCAL_LINKS_ACTIVE_ATTRIBUTE)).toBe(false)
    expect(link.getAttribute('role')).toBeNull()
    expect(link.getAttribute('tabindex')).toBeNull()

    expect(chartSpan.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)).toBe(false)
    expect(chartSpan.getAttribute('role')).toBeNull()
    expect(chartSpan.getAttribute('tabindex')).toBeNull()
    expect(chartSpan.querySelector('img')).toBeNull()
    expect(chartSpan.querySelector(`.${LOCAL_IMAGE_FALLBACK_CLASS}`)?.textContent).toBe('Chart')

    expect(brokenSpan.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)).toBe(false)
    expect(brokenSpan.getAttribute('role')).toBeNull()
    expect(brokenSpan.getAttribute('tabindex')).toBeNull()
    expect(brokenSpan.querySelector(`.${LOCAL_IMAGE_ERROR_CLASS}`)).toBeNull()
    expect(brokenSpan.querySelector(`.${LOCAL_IMAGE_FALLBACK_CLASS}`)?.textContent).toBe('Broken')

    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('re-upgrades links, re-hydrates images, releases prior leases, and clears detached tooltip targets on HTML updates', async () => {
    const [text, setText] = createSignal('[One](./one.md) ![First](./first.png)')
    const ctx = makeLocalLinkContext()
    const { container, unmount } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text={text()} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()
    await waitFor(() => expect(container.querySelector('img')).not.toBeNull())
    const firstUrl = container.querySelector('img')!.getAttribute('src')!

    vi.useFakeTimers()
    const linkOne = container.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./one.md"]`) as HTMLElement
    linkOne.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/one.md')
    vi.useRealTimers()

    // In-place replacement: pre-render next HTML so the body stays mounted without entering pending.
    const nextText = '[Two](./two.md) ![Second](./second.png)'
    requestMarkdownDocument(nextText)
    await settleWorkerReplies()
    setText(nextText)

    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    const linkTwo = container.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./two.md"]`) as HTMLElement
    expect(linkTwo.getAttribute('role')).toBe('button')
    expect(linkTwo.getAttribute('tabindex')).toBe('0')
    await waitFor(() => expect(container.querySelector('img')?.getAttribute('alt')).toBe('Second'))
    const secondUrl = container.querySelector('img')!.getAttribute('src')!

    // Transition through pending (unmount and remount of the body <div>).
    const hold = holdMarkdownRenders()
    setText('[Three](./three.md) ![Third](./third.png)')
    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeInTheDocument()
    await hold.release()

    const linkThree = container.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./three.md"]`) as HTMLElement
    expect(linkThree.getAttribute('role')).toBe('button')
    expect(linkThree.getAttribute('tabindex')).toBe('0')
    await waitFor(() => expect(container.querySelector('img')?.getAttribute('alt')).toBe('Third'))
    const thirdUrl = container.querySelector('img')!.getAttribute('src')!

    // Clearing the cache immediately revokes evicted entries whose leases were released,
    // while keeping the currently mounted image's lease alive until unmount.
    clearLocalMarkdownImageCache()
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith(firstUrl)
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith(secondUrl)
    expect(revokeObjectUrlSpy).not.toHaveBeenCalledWith(thirdUrl)

    unmount()
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith(thirdUrl)
  })

  it('tracks cache-miss image readiness in premeasureMode, omits tabindex and tooltip, and releases at READINESS_REQUEST_LIMIT_MS', async () => {
    const gate = deferred<ReturnType<typeof makeReadFileResponse>>()
    readFileSpy.mockReturnValueOnce(gate.promise)

    const ctx = makeLocalLinkContext()
    requestMarkdownDocument('[Guide](./guide.md) ![Photo](./photo.png)')
    await settleWorkerReplies()

    let readiness!: RenderReadinessScope
    const disposeRoot = createRoot((dispose) => {
      readiness = createRenderReadinessScope()
      return dispose
    })
    try {
      const { container } = render(() => (
        <MarkdownLocalLinkProvider value={ctx}>
          <MarkdownText
            text="[Guide](./guide.md) ![Photo](./photo.png)"
            context={{ readiness, premeasureMode: true }}
          />
        </MarkdownLocalLinkProvider>
      ))

      const body = container.querySelector(`.${markdownContent}`) as HTMLElement
      expect(body).not.toBeNull()
      const link = body.querySelector(`[${LOCAL_LINK_ATTRIBUTE}]`) as HTMLElement
      const imgSpan = body.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}]`) as HTMLElement
      expect(link.getAttribute('role')).toBe('button')
      expect(link.getAttribute('tabindex')).toBeNull()
      expect(imgSpan.getAttribute('tabindex')).toBeNull()
      expect(readiness.pending()).toBe(true)

      // Resolving the 4 KiB header read settles readiness with a sized premeasure
      // box without downloading a full payload or creating a blob URL.
      expect(readFileSpy).toHaveBeenCalledWith('w-1', expect.objectContaining({
        path: '/repo/docs/photo.png',
        limit: 4096n,
      }), expect.anything())
      gate.resolve(makeReadFileResponse(makePngBytes(24, 12)))
      await waitFor(() => expect(readiness.pending()).toBe(false))
      expect(container.querySelector(`.${markdownContent}`)).toBe(body)
      const sizedBox = body.querySelector('[data-local-image-premeasure-box]') as HTMLElement | null
      expect(sizedBox).not.toBeNull()
      expect(sizedBox?.style.width).toBe('24px')
      expect(createObjectUrlSpy).not.toHaveBeenCalled()

      // Hovering in premeasureMode mounts no tooltip.
      vi.useFakeTimers()
      link.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
      vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
      vi.useRealTimers()
    }
    finally {
      disposeRoot()
    }

    // Failing image settles readiness cleanly too.
    readFileSpy.mockResolvedValueOnce(makeReadFileResponse(new Uint8Array(0), 0n))
    requestMarkdownDocument('![Broken](./broken.png)')
    await settleWorkerReplies()
    let failReadiness!: RenderReadinessScope
    const disposeFail = createRoot((dispose) => {
      failReadiness = createRenderReadinessScope()
      return dispose
    })
    try {
      render(() => (
        <MarkdownLocalLinkProvider value={ctx}>
          <MarkdownText
            text="![Broken](./broken.png)"
            context={{ readiness: failReadiness, premeasureMode: true }}
          />
        </MarkdownLocalLinkProvider>
      ))
      await waitFor(() => expect(failReadiness.pending()).toBe(false))
    }
    finally {
      disposeFail()
    }

    // Hung read stops holding readiness after READINESS_REQUEST_LIMIT_MS.
    vi.useFakeTimers()
    readFileSpy.mockReturnValueOnce(new Promise(() => {}))
    requestMarkdownDocument('![Hung](./hung.png)')
    await settleWorkerReplies()
    let hungReadiness!: RenderReadinessScope
    const disposeHung = createRoot((dispose) => {
      hungReadiness = createRenderReadinessScope()
      return dispose
    })
    try {
      render(() => (
        <MarkdownLocalLinkProvider value={ctx}>
          <MarkdownText
            text="![Hung](./hung.png)"
            context={{ readiness: hungReadiness, premeasureMode: true }}
          />
        </MarkdownLocalLinkProvider>
      ))
      expect(hungReadiness.pending()).toBe(true)
      vi.advanceTimersByTime(READINESS_REQUEST_LIMIT_MS)
      expect(hungReadiness.pending()).toBe(false)
    }
    finally {
      disposeHung()
    }
  })

  it('keeps an in-flight local image RPC alive across streaming HTML updates without restarting', async () => {
    const gate = deferred<ReturnType<typeof makeReadFileResponse>>()
    let capturedSignal: AbortSignal | undefined
    readFileSpy.mockImplementationOnce((_workerId: string, _req: unknown, opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts?.signal
      return gate.promise
    })

    const initial = '![Chart](./stream.png)\n\nChunk 1'
    const updated = '![Chart](./stream.png)\n\nChunk 1 and Chunk 2'
    requestMarkdownDocument(initial)
    requestMarkdownDocument(updated)
    await settleWorkerReplies()

    const [text, setText] = createSignal(initial)
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={makeLocalLinkContext()}>
        <MarkdownText text={text()} />
      </MarkdownLocalLinkProvider>
    ))

    expect(readFileSpy).toHaveBeenCalledTimes(1)
    expect(capturedSignal?.aborted).toBe(false)

    // Streaming chunk replaces rendered HTML while the image fetch is still in flight.
    setText(updated)
    expect(capturedSignal?.aborted).toBe(false)
    expect(readFileSpy).toHaveBeenCalledTimes(1)

    gate.resolve(makeReadFileResponse(makePngBytes(40, 20)))
    await waitFor(() => {
      const img = container.querySelector('img') as HTMLImageElement | null
      expect(img).not.toBeNull()
      expect(img?.src).toBe('blob:test-local-img-1')
    })
  })

  it('hydrates local links and local images even when mounted into a detached container', async () => {
    readFileSpy.mockResolvedValueOnce(makeReadFileResponse(makePngBytes(30, 15)))
    const md = '[Spec](./spec.md) ![Diagram](./diagram.png)'
    requestMarkdownDocument(md)
    await settleWorkerReplies()

    const detached = document.createElement('div')
    const { unmount } = render(() => (
      <MarkdownLocalLinkProvider value={makeLocalLinkContext()}>
        <MarkdownText text={md} />
      </MarkdownLocalLinkProvider>
    ), { container: detached })

    try {
      expect(detached.isConnected).toBe(false)
      const link = detached.querySelector(`[${LOCAL_LINK_ATTRIBUTE}]`) as HTMLElement | null
      expect(link?.getAttribute('role')).toBe('button')
      expect(link?.getAttribute('tabindex')).toBe('0')

      await waitFor(() => {
        const img = detached.querySelector('img') as HTMLImageElement | null
        expect(img).not.toBeNull()
        expect(img?.src).toBe('blob:test-local-img-1')
      })
    }
    finally {
      unmount()
    }
  })
})

describe('MarkdownText remote link tooltips and link icons', () => {
  let blobCounter = 0

  beforeEach(() => {
    blobCounter = 0
    _resetLocalMarkdownImageCacheForTest()
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:test-remote-suite-img-${++blobCounter}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerFile, 'readFile').mockResolvedValue(makeReadFileResponse(makePngBytes()))
  })

  afterEach(() => {
    dismissActiveTooltip()
    _resetLocalMarkdownImageCacheForTest()
    window.getSelection()?.removeAllRanges()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('shows hover and focus tooltips for remote links without a provider, exposes IDN punycode, and dismisses on click', async () => {
    const { container } = render(() => (
      <MarkdownText text={'Visit [**Example** `docs`](https://example.com/docs "Ignored title") and [Site](https://bücher.example/docs)'} />
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    const anchors = Array.from(body.querySelectorAll<HTMLAnchorElement>('a[href]'))
    const exampleLink = anchors.find(a => a.getAttribute('href') === 'https://example.com/docs') as HTMLAnchorElement
    const idnLink = anchors.find(a => a.textContent === 'Site') as HTMLAnchorElement
    expect(exampleLink).toBeDefined()
    expect(idnLink).toBeDefined()
    expect(exampleLink.hasAttribute('title')).toBe(false)
    expect(idnLink.hasAttribute('title')).toBe(false)

    const strong = exampleLink.querySelector('strong') as HTMLElement
    const code = exampleLink.querySelector('code') as HTMLElement

    // Touch pointerover does not open a tooltip.
    exampleLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'touch' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Mouse pointerover shows the resolved URL after SHOW_DELAY_MS and stays open across child transitions.
    exampleLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS / 2)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    strong.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: code }))
    code.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: strong }))
    vi.advanceTimersByTime(SHOW_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')

    strong.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: code }))
    code.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: strong }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')

    // Leaving preserves the tooltip across HIDE_DELAY_MS; returning keeps it open.
    exampleLink.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')
    exampleLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')

    // Primary click dismisses immediately without calling preventDefault, and post-click child
    // transitions keep the tooltip closed.
    const primaryClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    exampleLink.dispatchEvent(primaryClick)
    expect(primaryClick.defaultPrevented).toBe(false)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    strong.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: code }))
    code.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: strong }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // A capture-phase click listener cancelling the click (matching interceptUntrustedLinkClicks)
    // still dismisses the tooltip and clears tracked state so immediate focusIn reopens it cleanly.
    exampleLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')

    const cancelInCapture = (ev: MouseEvent) => ev.preventDefault()
    container.addEventListener('click', cancelInCapture, { capture: true })
    try {
      const capturedClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
      exampleLink.dispatchEvent(capturedClick)
      expect(capturedClick.defaultPrevented).toBe(true)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    }
    finally {
      container.removeEventListener('click', cancelInCapture, { capture: true })
    }

    fireEvent.focusIn(exampleLink)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')
    exampleLink.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Internationalized Domain Name hosts expose punycode via anchor.href.
    idnLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://xn--bcher-kva.example/docs')
  })

  it('shows tooltips on blocked remote image anchors and image-wrapped remote links without invoking onActivate, and suppresses tooltips in premeasureMode', async () => {
    const onActivate = vi.fn()
    const ctx = makeLocalLinkContext({ onActivate })
    const md = '[Web](https://example.com/page) ![diagram](https://evil.example/x.png) [![Logo](./logo.svg)](https://example.com/home)'

    const normal = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text={md} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    const body = normal.container.querySelector(`.${markdownContent}`) as HTMLElement
    const webLink = body.querySelector('a[href="https://example.com/page"]') as HTMLAnchorElement
    const blockedLink = body.querySelector('a[href="https://evil.example/x.png"]') as HTMLAnchorElement
    const wrappedImgSpan = body.querySelector(`a[href="https://example.com/home"] [${LOCAL_IMAGE_ATTRIBUTE}="./logo.svg"]`) as HTMLElement

    blockedLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://evil.example/x.png')

    blockedLink.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: wrappedImgSpan }))
    wrappedImgSpan.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: blockedLink }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/home')

    const webClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    webLink.dispatchEvent(webClick)
    expect(webClick.defaultPrevented).toBe(false)

    const blockedClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    blockedLink.dispatchEvent(blockedClick)
    expect(blockedClick.defaultPrevented).toBe(false)
    expect(onActivate).not.toHaveBeenCalled()

    vi.useRealTimers()
    dismissActiveTooltip()
    normal.unmount()

    const premeasured = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text={md} context={{ premeasureMode: true }} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    const preBody = premeasured.container.querySelector(`.${markdownContent}`) as HTMLElement
    const preWebLink = preBody.querySelector('a[href="https://example.com/page"]') as HTMLAnchorElement
    expect(preWebLink.querySelector(`svg[${MARKDOWN_LINK_ICON_ATTRIBUTE}="remote"]`)).not.toBeNull()
    preWebLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: preBody }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('prepends the matching Lucide icon by kind and updates in place when flavor changes reactively', async () => {
    const [flavor, setFlavor] = createSignal<'posix' | 'win32'>('posix')
    const ctx = makeLocalLinkContext({
      get flavor() { return flavor() },
    })
    const md = '[File](./guide.md) [Dir](./docs/) [Img](./arch.png) [Ambig](./docs/nested) [WinDir](docs\\\\) [Web](https://example.com) ![Blocked](https://evil.example/a.png)'

    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text={md} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    const iconKindOf = (selector: string) =>
      container.querySelector(`${selector} > svg.${markdownLinkIconClass}`)?.getAttribute(MARKDOWN_LINK_ICON_ATTRIBUTE)

    expect(iconKindOf(`[${LOCAL_LINK_ATTRIBUTE}="./guide.md"]`)).toBe('file')
    expect(iconKindOf(`[${LOCAL_LINK_ATTRIBUTE}="./docs/"]`)).toBe('directory')
    expect(iconKindOf(`[${LOCAL_LINK_ATTRIBUTE}="./arch.png"]`)).toBe('image')
    expect(iconKindOf(`[${LOCAL_LINK_ATTRIBUTE}="./docs/nested"]`)).toBe('file')
    expect(iconKindOf(`[${LOCAL_LINK_ATTRIBUTE}="docs%5C"]`)).toBe('file')
    expect(iconKindOf('a[href="https://example.com"]')).toBe('remote')
    expect(iconKindOf('a[href="https://evil.example/a.png"]')).toBe('remote')

    setFlavor('win32')
    const winDir = container.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="docs%5C"]`) as HTMLElement
    expect(winDir.querySelectorAll(`.${markdownLinkIconClass}`)).toHaveLength(1)
    expect(iconKindOf(`[${LOCAL_LINK_ATTRIBUTE}="docs%5C"]`)).toBe('directory')
  })

  it('skips prepending icons on image-only links, standalone local images, and empty links while keeping icons on mixed image-plus-text links', async () => {
    const md = '[![Thumb](./thumb.png)](./doc.md) [![Logo](./logo.svg)](https://example.com) [![Pixel](data:image/png;base64,iVBORw0KGgo=)](https://example.com) [![Logo](./logo.svg) Docs](https://example.com/mixed) ![Solo](./solo.png) [](https://example.com/empty)'
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={makeLocalLinkContext()}>
        <MarkdownText text={md} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    const localImgLink = container.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./doc.md"]`) as HTMLElement
    const remoteImgLinks = container.querySelectorAll<HTMLAnchorElement>('a[href="https://example.com"]')
    const mixedLink = container.querySelector('a[href="https://example.com/mixed"]') as HTMLAnchorElement
    const soloImg = container.querySelector(`[${LOCAL_IMAGE_ATTRIBUTE}="./solo.png"]`) as HTMLElement
    const emptyLink = container.querySelector('a[href="https://example.com/empty"]') as HTMLAnchorElement

    expect(remoteImgLinks).toHaveLength(2)
    expect(localImgLink.querySelectorAll(`.${markdownLinkIconClass}`)).toHaveLength(0)
    expect(remoteImgLinks[0]!.querySelectorAll(`.${markdownLinkIconClass}`)).toHaveLength(0)
    expect(remoteImgLinks[1]!.querySelectorAll(`.${markdownLinkIconClass}`)).toHaveLength(0)
    expect(soloImg.querySelectorAll(`.${markdownLinkIconClass}`)).toHaveLength(0)
    expect(emptyLink.querySelectorAll(`.${markdownLinkIconClass}`)).toHaveLength(0)

    const mixedIcons = mixedLink.querySelectorAll(`.${markdownLinkIconClass}`)
    expect(mixedIcons).toHaveLength(1)
    expect(mixedIcons[0]?.getAttribute(MARKDOWN_LINK_ICON_ATTRIBUTE)).toBe('remote')
  })

  it('dismisses a local tooltip synchronously without disturbing an open remote tooltip across workerId transitions', async () => {
    const [workerId, setWorkerId] = createSignal('w-1')
    const ctx = makeLocalLinkContext({
      get workerId() { return workerId() },
    })

    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text="[Guide](./guide.md) [Web](https://example.com/keep)" />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    const guideLink = body.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./guide.md"]`) as HTMLElement
    const webLink = body.querySelector('a[href="https://example.com/keep"]') as HTMLAnchorElement

    // 1. Deactivating dismisses an open local tooltip synchronously, removes the local icon,
    // keeps the remote icon, and prevents a ghost tooltip when workerId reactivates.
    guideLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/guide.md')

    setWorkerId('')
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(guideLink.querySelector(`.${markdownLinkIconClass}`)).toBeNull()
    expect(webLink.querySelector(`svg[${MARKDOWN_LINK_ICON_ATTRIBUTE}="remote"]`)).not.toBeNull()

    setWorkerId('w-1')
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(guideLink.querySelector(`svg[${MARKDOWN_LINK_ICON_ATTRIBUTE}="file"]`)).not.toBeNull()

    // 2. Deactivating while a local tooltip is still visible during HIDE_DELAY_MS dismisses
    // it synchronously instead of leaving the stale local tooltip up until the timer fires.
    guideLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/guide.md')
    guideLink.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/guide.md')

    setWorkerId('')
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    setWorkerId('w-1')

    // 3. Deactivating while a local link is hovered and a remote link is focused dismisses the
    // local tooltip and hands tooltip ownership to the focused remote link.
    fireEvent.focusIn(webLink)
    guideLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/guide.md')

    setWorkerId('')
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    webLink.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    setWorkerId('w-1')

    // 4. Deactivating while a remote tooltip is open leaves the remote tooltip and icon intact.
    webLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')

    setWorkerId('')
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    expect(webLink.querySelector(`svg[${MARKDOWN_LINK_ICON_ATTRIBUTE}="remote"]`)).not.toBeNull()
  })

  it('dismisses an active remote link tooltip when HTML updates in place', async () => {
    const firstMd = '[One](https://one.example/a)'
    const secondMd = '[Two](https://two.example/b)'
    requestMarkdownDocument(firstMd)
    requestMarkdownDocument(secondMd)
    await settleWorkerReplies()

    const [text, setText] = createSignal(firstMd)
    const { container } = render(() => <MarkdownText text={text()} />)

    vi.useFakeTimers()
    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    const firstLink = body.querySelector('a[href="https://one.example/a"]') as HTMLAnchorElement
    firstLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://one.example/a')

    setText(secondMd)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    const secondLink = body.querySelector('a[href="https://two.example/b"]') as HTMLAnchorElement
    expect(secondLink.querySelector(`svg[${MARKDOWN_LINK_ICON_ATTRIBUTE}="remote"]`)).not.toBeNull()
  })

  it('dismisses remote tooltips on auxclick, resyncs after external dismissal, switches cleanly across nested blocked-image links, and preserves remote HIDE_DELAY_MS on workerId deactivation', async () => {
    const [workerId, setWorkerId] = createSignal('w-1')
    const ctx = makeLocalLinkContext({
      get workerId() { return workerId() },
    })
    const md = '[Web](https://example.com/keep) [![diagram](https://evil.example/x.png)](./docs/guide.md)'
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={ctx}>
        <MarkdownText text={md} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    const body = container.querySelector(`.${markdownContent}`) as HTMLElement
    const webLink = body.querySelector('a[href="https://example.com/keep"]') as HTMLAnchorElement
    const outerBlockedLink = body.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./docs/guide.md"]`) as HTMLElement
    const innerBlockedAnchor = outerBlockedLink.querySelector('a[href="https://evil.example/x.png"]') as HTMLAnchorElement
    const blockedChip = outerBlockedLink.querySelector('.blocked-remote-image-chip') as HTMLElement

    // Blocked-image-only local link skips an outer file icon while keeping the inner remote icon.
    expect(outerBlockedLink.querySelector(`:scope > svg.${markdownLinkIconClass}`)).toBeNull()
    expect(innerBlockedAnchor.querySelector(`:scope > svg[${MARKDOWN_LINK_ICON_ATTRIBUTE}="remote"]`)).not.toBeNull()

    // Middle-click (auxclick) dismisses the remote tooltip immediately, even when cancelled in capture phase.
    webLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    const cancelAux = (ev: MouseEvent) => ev.preventDefault()
    container.addEventListener('auxclick', cancelAux, { capture: true })
    try {
      webLink.dispatchEvent(new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    }
    finally {
      container.removeEventListener('auxclick', cancelAux, { capture: true })
    }

    // External dismissal (dismissActiveTooltip) while focused clears shownTarget so hover reopens the tooltip.
    fireEvent.focusIn(webLink)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    dismissActiveTooltip()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    webLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    webLink.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: body }))

    // Deactivating workerId while a remote tooltip is in its HIDE_DELAY_MS grace window keeps it open.
    webLink.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    setWorkerId('')
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    webLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/keep')
    webLink.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    setWorkerId('w-1')

    // Moving pointer from nested blocked-image anchor back onto the enclosing local link switches tooltip.
    innerBlockedAnchor.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://evil.example/x.png')

    innerBlockedAnchor.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: blockedChip }))
    blockedChip.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: innerBlockedAnchor }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/docs/docs/guide.md')
  })
})

describe('MarkdownText rich segments (mermaid and carousel)', () => {
  beforeEach(() => {
    _resetMarkdownCache()
    _resetLocalMarkdownImageCacheForTest()
  })

  afterEach(() => {
    dismissActiveTooltip()
    _resetLocalMarkdownImageCacheForTest()
    vi.restoreAllMocks()
  })

  it('keeps plain Markdown on the single-div fast path with no rich segment wrappers', async () => {
    const { container } = render(() => <MarkdownText text="Plain **bold** text." />)
    await settleWorkerReplies()

    const root = container.querySelector(`.${markdownContent}`) as HTMLElement
    expect(root).not.toBeNull()
    expect(root.querySelector(`.${markdownHtmlSegment}`)).toBeNull()
    expect(root.querySelector('strong')?.textContent).toBe('bold')
  })

  it('transitions smoothly from html to rich while streaming and preserves mounted MermaidBlock and CarouselBlock DOM identity', async () => {
    const [text, setText] = createSignal('Intro paragraph.')
    const { container } = render(() => (
      <MarkdownText text={text()} outputPreview />
    ))
    await settleWorkerReplies()
    expect(container.querySelector('[data-tool-output-preview]')).not.toBeNull()
    expect(container.querySelector('[data-mermaid-card]')).toBeNull()

    const richV1 = [
      'Intro paragraph.',
      '',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '````carousel',
      'Slide 1',
      '<!-- slide -->',
      'Slide 2',
      '````',
      '',
      'Tail chunk 1',
    ].join('\n')
    setText(richV1)
    await settleWorkerReplies()

    const root = container.querySelector(`.${markdownContent}`) as HTMLElement
    expect(root.hasAttribute('data-tool-output-preview')).toBe(true)
    const mermaidCardBefore = container.querySelector('[data-mermaid-card]')
    const carouselCardBefore = container.querySelector('[data-carousel-block]')
    expect(mermaidCardBefore).not.toBeNull()
    expect(carouselCardBefore).not.toBeNull()
    expect(container.querySelector('[data-mermaid-block] svg')).not.toBeNull()

    // Streaming prose below top-level rich blocks must keep earlier cards mounted with identical DOM nodes.
    setText(`${richV1}\n\nTail chunk 2 with more words`)
    await settleWorkerReplies()
    expect(container.querySelector('[data-mermaid-card]')).toBe(mermaidCardBefore)
    expect(container.querySelector('[data-carousel-block]')).toBe(carouselCardBefore)
  })

  it('propagates live streaming updates into blockquote-nested MermaidBlock without remounting and isolates nested Carousel local links and deferred images from outer HTML behaviors', async () => {
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockResolvedValue(makeReadFileResponse(makePngBytes(20, 20)))
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:nested-carousel-img')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const onActivate = vi.fn()
    const localCtx = makeLocalLinkContext({ onActivate })

    const openNested = [
      '> ```mermaid',
      '> flowchart LR',
      '>   X --> Y',
    ].join('\n')
    const closedNested = [
      '> ```mermaid',
      '> flowchart LR',
      '>   X --> Y',
      '> ```',
    ].join('\n')

    const [mermaidMd, setMermaidMd] = createSignal(openNested)
    const nestedView = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MarkdownText text={mermaidMd()} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    const nestedCardBefore = nestedView.container.querySelector('blockquote [data-mermaid-card]')
    expect(nestedCardBefore).not.toBeNull()
    expect(nestedView.container.querySelector('blockquote [data-mermaid-block] svg')).toBeNull()
    expect(nestedView.container.querySelector(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}]`)).not.toBeNull()

    setMermaidMd(closedNested)
    await settleWorkerReplies()
    expect(nestedView.container.querySelector('blockquote [data-mermaid-card]')).toBe(nestedCardBefore)
    expect(nestedView.container.querySelector('blockquote [data-mermaid-block] svg')).not.toBeNull()
    nestedView.unmount()

    // Blockquote-nested carousel with local link on slide 1 and deferred image on slide 3.
    const nestedCarouselV1 = [
      '> ````carousel',
      '> [Slide Link](./guide.md)',
      '> <!-- slide -->',
      '> Slide 2',
      '> <!-- slide -->',
      '> ![Deferred](./slide3.png)',
      '> ````',
    ].join('\n')
    const [carouselMd, setCarouselMd] = createSignal(nestedCarouselV1)
    const nestedCarousel = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MarkdownText text={carouselMd()} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    // Slide 3 (index 2 > ±1) image must NOT be eagerly hydrated by the outer blockquote HTML segment.
    expect(readFileSpy).not.toHaveBeenCalled()

    // Clicking local link inside nested carousel must fire onActivate ONCE (never double-fired by outer segment).
    const slideLink = nestedCarousel.container.querySelector(`blockquote [data-carousel-slide="0"] [${LOCAL_LINK_ATTRIBUTE}="./guide.md"]`) as HTMLElement
    expect(slideLink).not.toBeNull()
    fireEvent.click(slideLink)
    expect(onActivate).toHaveBeenCalledTimes(1)
    expect(onActivate).toHaveBeenCalledWith('./guide.md')

    // Streaming update remounts the nested portal cleanly without duplicating blocks or link handlers,
    // and both slot removal and unmount leave zero leaked portals.
    setCarouselMd(`${nestedCarouselV1}\n\nAfter quote`)
    await settleWorkerReplies()
    expect(nestedCarousel.container.querySelectorAll('blockquote [data-carousel-block]')).toHaveLength(1)
    expect(nestedCarousel.container.textContent).toContain('After quote')
    expect(readFileSpy).not.toHaveBeenCalled()

    const remountedSlideLink = nestedCarousel.container.querySelector(`blockquote [data-carousel-slide="0"] [${LOCAL_LINK_ATTRIBUTE}="./guide.md"]`) as HTMLElement
    expect(remountedSlideLink).not.toBeNull()
    fireEvent.click(remountedSlideLink)
    expect(onActivate).toHaveBeenCalledTimes(2)
    expect(onActivate).toHaveBeenLastCalledWith('./guide.md')

    setCarouselMd('Only prose after removal')
    await settleWorkerReplies()
    expect(nestedCarousel.container.querySelectorAll('[data-carousel-block]')).toHaveLength(0)
    expect(document.body.querySelectorAll('[data-carousel-block]')).toHaveLength(0)

    // Re-add then unmount to confirm disposal cleans up active portals as well.
    setCarouselMd(nestedCarouselV1)
    await settleWorkerReplies()
    expect(nestedCarousel.container.querySelectorAll('blockquote [data-carousel-block]')).toHaveLength(1)

    nestedCarousel.unmount()
    expect(nestedCarousel.container.querySelectorAll('[data-carousel-block]')).toHaveLength(0)
    expect(document.body.querySelectorAll('[data-carousel-block]')).toHaveLength(0)
  })

  it('keeps chatMessageUiState isolated across blockKeyPrefix siblings, carousel slides, and nested slots', async () => {
    const uiState = createMessageUiState({
      protectedIds: () => new Set(),
    })
    const makeCtx = () => ({
      getBlockUiState: (key: string) => uiState.getBlockUiState('msg-1', key),
      setBlockUiState: (key: string, val: string) =>
        uiState.setBlockUiState('msg-1', key, val),
    })
    const md = [
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '> ```mermaid',
      '> flowchart LR',
      '>   C --> D',
      '> ```',
      '',
      '````carousel',
      '```mermaid',
      'flowchart LR',
      '  S0A --> S0B',
      '```',
      '<!-- slide -->',
      '```mermaid',
      'flowchart LR',
      '  S1A --> S1B',
      '```',
      '````',
    ].join('\n')

    const { container } = render(() => (
      <div>
        <div data-testid="body-a">
          <MarkdownText text={md} context={withBlockKeyScope(makeCtx(), 'a:')} />
        </div>
        <div data-testid="body-b">
          <MarkdownText text={md} context={withBlockKeyScope(makeCtx(), 'b:')} />
        </div>
      </div>
    ))
    await settleWorkerReplies()

    const bodyA = container.querySelector('[data-testid="body-a"]') as HTMLElement
    const bodyB = container.querySelector('[data-testid="body-b"]') as HTMLElement
    expect(bodyA.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(4)
    expect(bodyB.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(4)

    const aTopSource = Array.from(bodyA.querySelectorAll('[role="radio"]'))
      .find(el => el.textContent === 'Source') as HTMLElement
    fireEvent.click(aTopSource)

    // Only top-level Mermaid in body A switched to Source; nested slot, carousel slides, and body B stay on Diagram.
    expect(bodyA.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(3)
    expect(bodyA.querySelector('blockquote [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyA.querySelector('[data-carousel-slide="0"] [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyA.querySelector('[data-carousel-slide="1"] [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyB.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(4)

    // Toggling Carousel Slide 0 Mermaid in body A to Source leaves Slide 1 and body B's slides on Diagram.
    const aSlide0Source = Array.from(bodyA.querySelectorAll('[data-carousel-slide="0"] [role="radio"]'))
      .find(el => el.textContent === 'Source') as HTMLElement
    fireEvent.click(aSlide0Source)

    expect(bodyA.querySelector('[data-carousel-slide="0"] [data-mermaid-block] svg')).toBeNull()
    expect(bodyA.querySelector('[data-carousel-slide="1"] [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyA.querySelector('blockquote [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyB.querySelector('[data-carousel-slide="0"] [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyB.querySelector('[data-carousel-slide="1"] [data-mermaid-block] svg')).not.toBeNull()
    expect(bodyB.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(4)
  })

  it('reports replacing readiness while streaming prefix grows and still dispatches when display is held', async () => {
    const [text, setText] = createSignal('Chunk 1')
    let scope!: RenderReadinessScope
    let paused = false

    const { container } = render(() => {
      scope = createRenderReadinessScope()
      return (
        <MarkdownText
          text={text()}
          context={{
            readiness: scope,
            syntaxHighlightingPaused: () => paused,
          }}
        />
      )
    })
    await settleWorkerReplies()
    expect(scope.pending()).toBe(false)
    expect(scope.replacing()).toBe(false)
    expect(scope.measurable()).toBe(true)
    expect(container.textContent).toContain('Chunk 1')

    // Hold worker replies while streaming extends the prefix during active scroll.
    paused = true
    const requested = recordRenderRequests()
    const hold = holdMarkdownRenders()
    setText('Chunk 1\n\nChunk 2')

    // Previous DOM stays mounted (not pending), worker render is still dispatched
    // despite scroll hold, and readiness marks the row replacing so stale height is not committed.
    expect(requested()).toEqual(['Chunk 1\n\nChunk 2'])
    expect(scope.pending()).toBe(false)
    expect(scope.replacing()).toBe(true)
    expect(scope.measurable()).toBe(false)
    expect(container.textContent).toContain('Chunk 1')

    void hold.release()
    await settleWorkerReplies()
    expect(scope.pending()).toBe(false)
    expect(scope.replacing()).toBe(false)
    expect(scope.measurable()).toBe(true)
    expect(container.textContent).toContain('Chunk 2')
  })

  it('keeps previous rendered DOM visible across non-prefix edits when keepPreviousWhileRendering is enabled', async () => {
    const [text, setText] = createSignal('# Revision 1\n\nOriginal paragraph.')
    let scope!: RenderReadinessScope

    const { container } = render(() => {
      scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
      return (
        <MarkdownText
          text={text()}
          context={{
            readiness: scope,
            keepPreviousWhileRendering: true,
          }}
        />
      )
    })
    await settleWorkerReplies()
    expect(container.textContent).toContain('Original paragraph.')
    expect(scope.measurable()).toBe(true)

    const hold = holdMarkdownRenders()
    setText('# Revision 2\n\nCompletely rewritten body.')

    expect(container.querySelector('[data-testid="markdown-pending"]')).toBeNull()
    expect(container.textContent).toContain('Original paragraph.')
    expect(scope.pending()).toBe(false)
    expect(scope.replacing()).toBe(true)
    expect(scope.measurable()).toBe(false)

    void hold.release()
    await settleWorkerReplies()
    expect(container.textContent).toContain('Completely rewritten body.')
    expect(scope.replacing()).toBe(false)
    expect(scope.measurable()).toBe(true)

    // Without keepPreviousWhileRendering, a non-prefix edit still shows the pending skeleton.
    const [defaultText, setDefaultText] = createSignal('# First')
    let defaultScope!: RenderReadinessScope
    const defaultView = render(() => {
      defaultScope = createRenderReadinessScope({ drawsOwnSkeleton: true })
      return <MarkdownText text={defaultText()} context={{ readiness: defaultScope }} />
    })
    await settleWorkerReplies()
    const defaultHold = holdMarkdownRenders()
    setDefaultText('# Completely different')
    expect(defaultView.container.querySelector('[data-testid="markdown-pending"]')).not.toBeNull()
    expect(defaultScope.pending()).toBe(true)
    expect(defaultScope.replacing()).toBe(false)
    void defaultHold.release()
    await settleWorkerReplies()
    defaultView.unmount()
  })

  it('preserves failed local-image error text across streaming chunks, emits data-local-links-active on segments, respects nonInteractive, and keeps nested portal dialogs mounted across streaming updates', async () => {
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockRejectedValue(new Error('ENOENT'))
    const localCtx = makeLocalLinkContext()

    // 1. TRAPS-12 + WRAPPERS-12: failed local-image error text survives a streaming update,
    // and MarkdownHtmlSegmentView emits data-local-links-active on its host div.
    const imgV1 = '![Missing](./missing.png)\n\n```mermaid\nflowchart LR\n  A --> B\n```'
    const imgV2 = `${imgV1}\n\nExtra trailing text`
    const [imgMd, setImgMd] = createSignal(imgV1)
    const imgView = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MarkdownText text={imgMd()} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(imgView.container.querySelector(`.${LOCAL_IMAGE_ERROR_CLASS}`)?.textContent).toBeTruthy()
    })
    const segmentDiv = imgView.container.querySelector(`.${markdownHtmlSegment}`) as HTMLElement
    expect(segmentDiv.hasAttribute(LOCAL_LINKS_ACTIVE_ATTRIBUTE)).toBe(true)

    // Streaming update replaces the segment HTML without losing the stored error text.
    setImgMd(imgV2)
    await settleWorkerReplies()
    expect(imgView.container.querySelector(`.${LOCAL_IMAGE_ERROR_CLASS}`)?.textContent).toBeTruthy()
    imgView.unmount()

    // 2. WRAPPERS-13: nonInteractive suppresses data-local-links-active, link icons, and E2EE image reads.
    readFileSpy.mockClear()
    const nonIntView = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MarkdownText text="[Spec](./spec.md) [Web](https://example.com) ![Pic](./pic.png)" nonInteractive />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()
    expect(nonIntView.container.querySelector(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}]`)).toBeNull()
    expect(nonIntView.container.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}]`)).toBeNull()
    expect(readFileSpy).not.toHaveBeenCalled()
    nonIntView.unmount()

    // 3. WRAPPERS-15: streaming surrounding blockquote text must NOT remount a nested MermaidBlock or close its expanded dialog.
    const nestedV1 = '> Before\n>\n> ```mermaid\n> flowchart LR\n>   A --> B\n> ```'
    const nestedV2 = `${nestedV1}\n>\n> After streamed chunk`
    const [nestedMd, setNestedMd] = createSignal(nestedV1)
    const nestedView = render(() => <MarkdownText text={nestedMd()} />)
    await settleWorkerReplies()

    const expandBtn = nestedView.container.querySelector('blockquote button[aria-label="Expand Diagram"]') as HTMLButtonElement
    fireEvent.click(expandBtn)
    expect(screen.getByTestId('mermaid-expand-dialog')).not.toBeNull()

    setNestedMd(nestedV2)
    await settleWorkerReplies()
    expect(screen.getByTestId('mermaid-expand-dialog')).not.toBeNull()
    nestedView.unmount()
  })
})

describe('in-document fragment links', () => {
  it('jumps across Mermaid segments without a MarkdownLocalLinkProvider, supports keyboard activation, and shows a # tooltip', async () => {
    const onAnchorJump = vi.fn()
    const md = [
      '# Top',
      '',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      'Back to [Top](#top) or [Missing](#L42).',
    ].join('\n')
    const onUnresolvedFragment = vi.fn()
    const { container } = render(() => (
      <MarkdownText
        text={md}
        context={{ onAnchorJump, onUnresolvedFragment }}
      />
    ))
    await settleWorkerReplies()

    vi.useFakeTimers()
    try {
      const topLink = container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#top"]`)!
      const topHeading = container.querySelector<HTMLElement>(`h1[${MARKDOWN_ANCHOR_ATTRIBUTE}="top"]`)!
      expect(topLink.getAttribute('role')).toBe('button')
      expect(topLink.getAttribute('tabindex')).toBe('0')
      expect(topLink.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}="fragment"]`)).not.toBeNull()

      // Hover tooltip shows #top even without MarkdownLocalLinkProvider.
      topLink.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('#top')
      topLink.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse' }))
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      dismissActiveTooltip()

      // Click jumps to heading and notifies onAnchorJump.
      fireEvent.click(topLink)
      expect(topHeading.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
      expect(onAnchorJump).toHaveBeenCalledWith('top')

      // Keyboard Enter activates unresolved fragment callback.
      const missingLink = container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#L42"]`)!
      fireEvent.keyDown(missingLink, { key: 'Enter' })
      expect(onUnresolvedFragment).toHaveBeenCalledWith('L42')

      // Space also activates.
      onUnresolvedFragment.mockClear()
      fireEvent.keyDown(missingLink, { key: ' ' })
      expect(onUnresolvedFragment).toHaveBeenCalledWith('L42')
    }
    finally {
      dismissActiveTooltip()
      vi.useRealTimers()
    }
  })

  it('suppresses the # icon on GFM footnote superscripts and backref arrows while jumping both ways', async () => {
    const md = 'Body text[^1].\n\n[^1]: Footnote content.'
    const { container } = render(() => <MarkdownText text={md} />)
    await settleWorkerReplies()

    const fnRef = container.querySelector<HTMLElement>(`sup [${FRAGMENT_LINK_ATTRIBUTE}="#user-content-fn-1"]`)!
    const fnLi = container.querySelector<HTMLElement>(`li[${MARKDOWN_ANCHOR_ATTRIBUTE}="user-content-fn-1"]`)!
    const backref = container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#user-content-fnref-1"][data-footnote-backref]`)!

    expect(fnRef.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}]`)).toBeNull()
    expect(backref.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}]`)).toBeNull()

    fireEvent.click(fnRef)
    expect(fnLi.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)

    fireEvent.click(backref)
    expect(fnLi.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(false)
    expect(fnRef.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
  })

  it('excludes fragment-wrapped local images from data-local-image-clickable so clicking jumps to the anchor', async () => {
    const onActivate = vi.fn()
    const localCtx = makeLocalLinkContext({ onActivate })
    const md = '# Top\n\n[![Diagram](./img.png)](#top)'
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MarkdownText text={md} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()

    const imgSpan = container.querySelector<HTMLElement>(`[${LOCAL_IMAGE_ATTRIBUTE}="./img.png"]`)!
    expect(imgSpan.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)).toBe(false)

    fireEvent.click(imgSpan)
    expect(onActivate).not.toHaveBeenCalled()
    expect(container.querySelector(`h1[${MARKDOWN_ANCHOR_ATTRIBUTE}="top"]`)?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
  })

  it('isolates carousel slide anchors and strips outer document callbacks inside carousel slides', async () => {
    const onAnchorJump = vi.fn()
    const onUnresolvedFragment = vi.fn()
    const md = [
      'Jump to [Outer Sec](#sec).',
      '',
      '````carousel',
      '## Sec',
      '',
      'Slide 1 [missing](#nope)',
      '<!-- slide -->',
      '## Sec',
      '',
      'Slide 2 [jump](#sec)',
      '````',
      '',
      '## Sec',
      '',
      'Outer body.',
    ].join('\n')

    const { container } = render(() => (
      <MarkdownText
        text={md}
        context={{ onAnchorJump, onUnresolvedFragment }}
      />
    ))
    await settleWorkerReplies()

    // Outer #sec skips slide headings and targets the outer heading.
    const outerLink = container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#sec"]`)!
    fireEvent.click(outerLink)
    const outerHeading = [
      ...container.querySelectorAll<HTMLElement>(`h2[${MARKDOWN_ANCHOR_ATTRIBUTE}="sec"]`),
    ].find(el => el.closest('[data-carousel-block]') === null)!
    expect(outerHeading.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    expect(onAnchorJump).toHaveBeenCalledTimes(1)

    // Clicking an unresolved fragment inside Slide 1 never invokes outer onUnresolvedFragment.
    const slide1Missing = container.querySelector<HTMLElement>('[data-carousel-slide="0"] [data-fragment-link="#nope"]')!
    fireEvent.click(slide1Missing)
    expect(onUnresolvedFragment).not.toHaveBeenCalled()

    // Clicking #sec inside Slide 2 stays inside Slide 2 and never invokes outer onAnchorJump.
    onAnchorJump.mockClear()
    const slide2 = container.querySelector<HTMLElement>('[data-carousel-slide="1"]')!
    const slide2Link = slide2.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#sec"]`)!
    const slide2Heading = slide2.querySelector<HTMLElement>(`h2[${MARKDOWN_ANCHOR_ATTRIBUTE}="sec"]`)!
    expect(slide2.querySelector(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)).not.toBeNull()
    fireEvent.click(slide2Link)
    expect(slide2Heading.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    expect(onAnchorJump).not.toHaveBeenCalled()

    // Open expanded carousel dialog (`CarouselExpandedDialog`): slides stay isolated and strip outer callbacks.
    const expandBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Expand Slides"]')!
    fireEvent.click(expandBtn)
    const dialog = document.body.querySelector<HTMLElement>('[data-testid="carousel-expand-dialog"]')!
    expect(dialog).not.toBeNull()
    const expandedDocs = dialog.querySelectorAll<HTMLElement>(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)
    expect(expandedDocs.length).toBeGreaterThanOrEqual(2)
    const expandedSlide1 = expandedDocs[0]!
    const expandedSlide2 = expandedDocs[1]!

    fireEvent.click(expandedSlide1.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#nope"]`)!)
    expect(onUnresolvedFragment).not.toHaveBeenCalled()

    fireEvent.click(expandedSlide2.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#sec"]`)!)
    expect(expandedSlide2.querySelector(`h2[${MARKDOWN_ANCHOR_ATTRIBUTE}="sec"]`)?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    expect(expandedSlide1.querySelector(`h2[${MARKDOWN_ANCHOR_ATTRIBUTE}="sec"]`)?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(false)
    expect(onAnchorJump).not.toHaveBeenCalled()
  })

  it('suppresses fragment interactivity in premeasureMode and nonInteractive, clears stale selection, and fires onContentApplied on Mermaid-only docs', async () => {
    const preView = render(() => (
      <MarkdownText text={'# Top\n\n[Jump](#top)'} context={{ premeasureMode: true }} />
    ))
    await settleWorkerReplies()
    const preLink = preView.container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#top"]`)!
    expect(preLink.hasAttribute('tabindex')).toBe(false)
    fireEvent.click(preLink)
    expect(preView.container.querySelector(`[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).toBeNull()
    preView.unmount()

    const nonIntView = render(() => (
      <MarkdownText text={'# Top\n\n[Jump](#top)'} nonInteractive />
    ))
    await settleWorkerReplies()
    const nonIntLink = nonIntView.container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#top"]`)!
    expect(nonIntLink.hasAttribute('role')).toBe(false)
    expect(nonIntLink.hasAttribute('tabindex')).toBe(false)
    nonIntView.unmount()

    // Clears previous data-md-line-selected on anchor jump.
    const jumpView = render(() => <MarkdownText text={'# Top\n\nParagraph\n\n[Jump](#top)'} />)
    await settleWorkerReplies()
    const para = jumpView.container.querySelector('p')!
    para.setAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE, '')
    fireEvent.click(jumpView.container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#top"]`)!)
    expect(para.hasAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE)).toBe(false)
    jumpView.unmount()

    // Fires onContentApplied even for a Mermaid-only document with zero MarkdownHtmlBody segments.
    const onContentApplied = vi.fn()
    const mermaidView = render(() => (
      <MarkdownText
        text={'```mermaid\nflowchart LR\n  A --> B\n```'}
        context={{ onContentApplied }}
      />
    ))
    await settleWorkerReplies()
    expect(onContentApplied).toHaveBeenCalled()
    mermaidView.unmount()
  })

  it('persists <details> toggle state across remounts, streaming updates, flat-to-rich transitions, premeasureMode, and blockKeyPrefix siblings', async () => {
    const uiState = createMessageUiState({
      protectedIds: () => new Set(),
    })
    const makeCtx = () => ({
      getBlockUiState: (key: string) => uiState.getBlockUiState('msg-details', key),
      setBlockUiState: (key: string, val: string) => uiState.setBlockUiState('msg-details', key, val),
    })

    const initialMd = [
      '<details>',
      '<summary>Section A</summary>',
      '',
      'Body A',
      '',
      '</details>',
      '',
      '<details open>',
      '<summary>Section B</summary>',
      '',
      'Body B',
      '',
      '</details>',
    ].join('\n')

    const [md, setMd] = createSignal(initialMd)
    const firstMount = render(() => <MarkdownText text={md()} context={makeCtx()} />)
    await settleWorkerReplies()

    const details0 = firstMount.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    const details1 = firstMount.container.querySelector<HTMLDetailsElement>('details[data-md-details="1"]')!
    expect(details0.open).toBe(false)
    expect(details1.open).toBe(true)

    // User toggles both sections.
    details0.open = true
    details0.dispatchEvent(new Event('toggle'))
    details1.open = false
    details1.dispatchEvent(new Event('toggle'))

    expect(uiState.getBlockUiState('msg-details', 'd:0')).toBe('open')
    expect(uiState.getBlockUiState('msg-details', 'd:1')).toBe('closed')

    // Streaming append that also turns the flat HTML doc into a rich document preserves toggle states.
    setMd(`${initialMd}\n\n\`\`\`mermaid\nflowchart LR\n  A --> B\n\`\`\``)
    await settleWorkerReplies()
    expect(firstMount.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')?.open).toBe(true)
    expect(firstMount.container.querySelector<HTMLDetailsElement>('details[data-md-details="1"]')?.open).toBe(false)

    // Unmount and remount (simulating virtualized chat scroll) restores persisted toggle states.
    firstMount.unmount()
    const remount = render(() => <MarkdownText text={md()} context={makeCtx()} />)
    await settleWorkerReplies()
    expect(remount.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')?.open).toBe(true)
    expect(remount.container.querySelector<HTMLDetailsElement>('details[data-md-details="1"]')?.open).toBe(false)
    remount.unmount()

    // premeasureMode restores persisted states synchronously without writing back.
    const setSpy = vi.fn()
    const premeasure = render(() => (
      <MarkdownText
        text={initialMd}
        context={{
          premeasureMode: true,
          getBlockUiState: key => uiState.getBlockUiState('msg-details', key),
          setBlockUiState: setSpy,
        }}
      />
    ))
    await settleWorkerReplies()
    const pre0 = premeasure.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    const pre1 = premeasure.container.querySelector<HTMLDetailsElement>('details[data-md-details="1"]')!
    expect(pre0.open).toBe(true)
    expect(pre1.open).toBe(false)
    pre0.open = false
    pre0.dispatchEvent(new Event('toggle'))
    expect(setSpy).not.toHaveBeenCalled()
    premeasure.unmount()

    // Sibling Markdown bodies with distinct blockKeyPrefix stay isolated.
    const siblings = render(() => (
      <div>
        <div data-testid="sib-a">
          <MarkdownText text={initialMd} context={withBlockKeyScope(makeCtx(), 'a:')} />
        </div>
        <div data-testid="sib-b">
          <MarkdownText text={initialMd} context={withBlockKeyScope(makeCtx(), 'b:')} />
        </div>
      </div>
    ))
    await settleWorkerReplies()
    const sibA0 = siblings.container.querySelector<HTMLDetailsElement>('[data-testid="sib-a"] details[data-md-details="0"]')!
    const sibB0 = siblings.container.querySelector<HTMLDetailsElement>('[data-testid="sib-b"] details[data-md-details="0"]')!
    expect(sibA0.open).toBe(false)
    expect(sibB0.open).toBe(false)
    sibA0.open = true
    sibA0.dispatchEvent(new Event('toggle'))
    expect(uiState.getBlockUiState('msg-details', 'a:d:0')).toBe('open')
    expect(uiState.getBlockUiState('msg-details', 'b:d:0')).toBeUndefined()
    expect(sibB0.open).toBe(false)
    siblings.unmount()
  })

  it('keeps unclosed <details> as literal text until </details> arrives and opens ancestor <details> on fragment anchor jump', async () => {
    const [text, setText] = createSignal('<details>\n<summary>Streaming</summary>\n\n## Deep Target\n\nBody')
    const view = render(() => <MarkdownText text={text()} />)
    await settleWorkerReplies()
    expect(view.container.querySelector('details')).toBeNull()
    expect(view.container.textContent).toContain('<details>')

    // Closing tag arrives alongside a fragment jump link to the heading inside `<details>`.
    setText('[Jump](#deep-target)\n\n<details>\n<summary>Ready [see](./file.ts)</summary>\n\n## Deep Target\n\nBody\n\n</details>')
    await settleWorkerReplies()

    const details = view.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    expect(details).not.toBeNull()
    expect(details.open).toBe(false)

    // Clicking the fragment link reveals the heading by opening its closed ancestor `<details>`.
    fireEvent.click(view.container.querySelector<HTMLElement>(`[${FRAGMENT_LINK_ATTRIBUTE}="#deep-target"]`)!)
    expect(details.open).toBe(true)
    expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_ATTRIBUTE}="deep-target"]`)?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    view.unmount()

    // Clicking a local link inside `<summary>` calls preventDefault so the browser does not toggle `<details>`.
    const activated: string[] = []
    const summaryLinkView = render(() => (
      <MarkdownLocalLinkProvider
        value={{
          workerId: 'w-1',
          baseDir: '/repo',
          workingDir: '/repo',
          homeDir: '/home/dev',
          flavor: 'posix',
          onActivate: href => activated.push(href),
        }}
      >
        <MarkdownText text={'<details>\n<summary>Inspect [app.ts](./app.ts)</summary>\n\nBody\n\n</details>'} />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()
    const summaryLink = summaryLinkView.container.querySelector<HTMLElement>(`[${LOCAL_LINK_ATTRIBUTE}="./app.ts"]`)!
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    summaryLink.dispatchEvent(clickEvent)
    expect(activated).toEqual(['./app.ts'])
    expect(clickEvent.defaultPrevented).toBe(true)
    summaryLinkView.unmount()

    // Carousel slide `<details>` keys stay isolated from outer document `<details>` keys.
    const carouselUi = createMessageUiState({
      protectedIds: () => new Set(),
    })
    const carouselMd = [
      '<details><summary>Outer</summary>Outer body</details>',
      '',
      '````carousel',
      '<details><summary>Slide 0</summary>Slide 0 body</details>',
      '',
      '<!-- slide -->',
      '',
      '<details><summary>Slide 1</summary>Slide 1 body</details>',
      '````',
    ].join('\n')
    const carouselView = render(() => (
      <MarkdownText
        text={carouselMd}
        context={{
          getBlockUiState: key => carouselUi.getBlockUiState('msg-c', key),
          setBlockUiState: (key, val) => carouselUi.setBlockUiState('msg-c', key, val),
        }}
      />
    ))
    await settleWorkerReplies()
    const outerDetails = carouselView.container.querySelector<HTMLDetailsElement>(':scope > div > div > details[data-md-details="0"]')!
    const slide0Details = carouselView.container.querySelector<HTMLDetailsElement>('[data-carousel-slide="0"] details[data-md-details="0"]')!
    const slide1Details = carouselView.container.querySelector<HTMLDetailsElement>('[data-carousel-slide="1"] details[data-md-details="0"]')!
    slide0Details.open = true
    slide0Details.dispatchEvent(new Event('toggle'))
    expect(outerDetails.open).toBe(false)
    expect(slide0Details.open).toBe(true)
    expect(slide1Details.open).toBe(false)
    expect(carouselUi.getBlockUiState('msg-c', 'd:0')).toBeUndefined()
    expect(carouselUi.getBlockUiState('msg-c', 'c:1:s0:d:0')).toBe('open')
    expect(carouselUi.getBlockUiState('msg-c', 'c:1:s1:d:0')).toBeUndefined()
    carouselView.unmount()

    // Without a host `getBlockUiState`, component-local fallback preserves toggle state across in-place updates.
    const [localMd, setLocalMd] = createSignal('<details><summary>Local</summary>First</details>')
    const localView = render(() => <MarkdownText text={localMd()} />)
    await settleWorkerReplies()
    const localDetails = localView.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    localDetails.open = true
    localDetails.dispatchEvent(new Event('toggle'))
    setLocalMd('<details><summary>Local</summary>First</details>\n\nSecond paragraph')
    await settleWorkerReplies()
    expect(localView.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')?.open).toBe(true)
    localView.unmount()

    // Reactive external `getBlockUiState` updates sync DOM `open`, and `nonInteractive` suppresses writes.
    const [externalState, setExternalState] = createSignal<string | undefined>(undefined)
    const reactiveView = render(() => (
      <MarkdownText
        text="<details><summary>Ext</summary>Body</details>"
        context={{
          getBlockUiState: () => externalState(),
        }}
      />
    ))
    await settleWorkerReplies()
    const reactiveDetails = reactiveView.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    expect(reactiveDetails.open).toBe(false)
    setExternalState('open')
    expect(reactiveDetails.open).toBe(true)
    setExternalState('closed')
    expect(reactiveDetails.open).toBe(false)
    reactiveView.unmount()

    const nonInteractiveSet = vi.fn()
    const nonInteractiveView = render(() => (
      <MarkdownText
        text="<details><summary>Peek</summary>Body</details>"
        nonInteractive
        context={{ setBlockUiState: nonInteractiveSet }}
      />
    ))
    await settleWorkerReplies()
    const nonIntDetails = nonInteractiveView.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    nonIntDetails.open = true
    nonIntDetails.dispatchEvent(new Event('toggle'))
    expect(nonInteractiveSet).not.toHaveBeenCalled()
    nonInteractiveView.unmount()
  })
})
