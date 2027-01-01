import type { HtmlPreviewAnchorHandle } from '~/components/artifacts/ArtifactHtmlPreview'
import type { SelectionComment } from '~/components/common/selectionComment'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { batch, createEffect, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { SelectionCommentContext } from '~/components/common/selectionComment'
import { MAX_ARTIFACT_MARKUP_BYTES, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { shownFileView } from '~/test-support/fileReview'
import { FileViewerCommentsContext } from './fileViewerComments'

const showWarnToastMock = vi.fn()
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => showWarnToastMock(...args),
}))

let latestOnAnchorHandle: ((handle: HtmlPreviewAnchorHandle) => void) | undefined
let latestOnStaticMount: ((region: HTMLElement | undefined) => void) | undefined
let latestTextTarget: FileNavigationTarget | undefined
let latestTextConsume: ((nonce: number) => void) | undefined
let previewMountCount = 0
let parse5CallCount = 0

vi.mock('parse5', async () => {
  const actual = await vi.importActual<typeof import('parse5')>('parse5')
  return {
    ...actual,
    parse: (...args: Parameters<typeof actual.parse>) => {
      parse5CallCount += 1
      return actual.parse(...args)
    },
  }
})

vi.mock('~/components/artifacts/ArtifactHtmlPreview', async () => {
  const actual = await vi.importActual<typeof import('~/components/artifacts/ArtifactHtmlPreview')>('~/components/artifacts/ArtifactHtmlPreview')
  return {
    ...actual,
    ArtifactHtmlPreview: (props: {
      bytes: Uint8Array
      visible: boolean
      onAnchorHandle?: (handle: HtmlPreviewAnchorHandle) => void
      onStaticMount?: (region: HTMLElement | undefined) => void
    }) => {
      previewMountCount += 1
      createEffect(() => {
        latestOnAnchorHandle = props.onAnchorHandle
        latestOnStaticMount = props.onStaticMount
      })
      return (
        <output>
          {props.visible
            ? new TextDecoder().decode(props.bytes)
            : 'Hidden preview'}
        </output>
      )
    },
  }
})

vi.mock('./TextFileView', async () => {
  const actual = await vi.importActual<typeof import('./TextFileView')>('./TextFileView')
  return {
    ...actual,
    TextFileView: (props: {
      content: Uint8Array
      navigationTarget?: FileNavigationTarget | undefined
      onNavigationConsumed?: ((nonce: number) => void) | undefined
    }) => {
      createEffect(() => {
        latestTextTarget = props.navigationTarget
        latestTextConsume = props.onNavigationConsumed
      })
      return (
        <pre
          aria-label="File source"
          data-nav-target={props.navigationTarget
            ? JSON.stringify(props.navigationTarget)
            : ''}
        >
          {new TextDecoder().decode(props.content)}
        </pre>
      )
    },
  }
})

const { HtmlFileView } = await import('./HtmlFileView')

const bytes = new TextEncoder().encode('<p>Preview fixture</p>')

afterEach(() => {
  cleanup()
  showWarnToastMock.mockReset()
  latestOnAnchorHandle = undefined
  latestOnStaticMount = undefined
  latestTextTarget = undefined
  latestTextConsume = undefined
  previewMountCount = 0
  parse5CallCount = 0
})

describe('HtmlFileView', () => {
  it('opens the current complete HTML bytes from Preview and Source', () => {
    const open = vi.fn()
    const [content, setContent] = createSignal(bytes)
    const [size, setSize] = createSignal(bytes.length)
    const [available, setAvailable] = createSignal(true)
    const action = () => screen.queryByRole('button', { name: 'Open in Offline Browser Tab' })
    render(() => (
      <HtmlFileView
        bytes={content()}
        totalSize={size()}
        filePath="/work/report.html"
        visible
        onOpenInOfflineBrowserTab={available()
          ? open
          : undefined}
      />
    ))
    fireEvent.click(action()!)
    expect(open).toHaveBeenCalledExactlyOnceWith(bytes)
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    const updated = new TextEncoder().encode('<p>New version</p>')
    setContent(updated)
    expect(action()).toBeNull()
    setSize(updated.length)
    fireEvent.click(action()!)
    expect(open).toHaveBeenLastCalledWith(updated)
    setAvailable(false)
    expect(action()).toBeNull()
    setAvailable(true)
    setContent(new Uint8Array())
    setSize(0)
    expect(action()).toBeNull()
    const oversized = new Uint8Array(MAX_ARTIFACT_SOURCE_BYTES + 1)
    setContent(oversized)
    setSize(oversized.length)
    expect(action()).toBeNull()
    setContent(oversized.subarray(1))
    setSize(MAX_ARTIFACT_SOURCE_BYTES)
    expect(action()).toBeEnabled()
  })

  it('starts in Preview for complete eligible bytes, places Preview before Source, and falls back to Source if the file becomes ineligible', () => {
    const [visible, setVisible] = createSignal(true)
    const [totalSize, setTotalSize] = createSignal(bytes.length)
    render(() => <HtmlFileView bytes={bytes} totalSize={totalSize()} filePath="/work/report.html" visible={visible()} />)
    const radios = screen.getAllByRole('radio')
    expect(radios.map(radio => radio.textContent)).toEqual(['Preview', 'Source'])
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
    expect(screen.queryByLabelText('File source')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('<p>Preview fixture</p>')
    setVisible(false)
    expect(screen.getByRole('status')).toHaveTextContent('Hidden preview')
    setVisible(true)

    // Reactive transition to oversized/incomplete bytes falls back to Source and disables Preview.
    setTotalSize(MAX_ARTIFACT_MARKUP_BYTES + 1)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByLabelText('File source')).toHaveTextContent('<p>Preview fixture</p>')

    setTotalSize(bytes.length)
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(screen.getByLabelText('File source')).toHaveTextContent('<p>Preview fixture</p>')
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it.each([bytes.length + 1, MAX_ARTIFACT_MARKUP_BYTES + 1])('keeps Source when the selected total is %s bytes and the input is incomplete', (totalSize) => {
    render(() => <HtmlFileView bytes={bytes} totalSize={totalSize} filePath="/work/report.html" visible />)
    const preview = screen.getByRole('radio', { name: 'Preview' })
    expect(preview).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(preview)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(screen.getByLabelText('File source')).toHaveTextContent('Preview fixture')
    expect(screen.getByRole('status')).toHaveTextContent('HTML preview requires a complete file')
  })

  it('resolves id and name attributes before line numbers in Source mode and forwards line fallbacks', () => {
    const html = new TextEncoder().encode([
      '<div>top</div>',
      '<h2 id="summary">Summary</h2>',
      '<a name="legacy">Legacy</a>',
      '<p id="L2">Real L2 anchor</p>',
    ].join('\n'))
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'summary', nonce: 1 })
    const onConsumed = vi.fn()

    render(() => (
      <HtmlFileView
        bytes={html}
        totalSize={html.length}
        filePath="/work/doc.html"
        visible
        navigationTarget={target()}
        onNavigationConsumed={onConsumed}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))

    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 2, endLine: 2 },
        nonce: 1,
      }),
    )
    latestTextConsume?.(1)
    expect(onConsumed).toHaveBeenCalledWith(1)

    setTarget({ fragment: 'legacy', nonce: 2 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 3, endLine: 3 },
        nonce: 2,
      }),
    )

    // Real id="L2" on line 4 beats line number 2.
    setTarget({ fragment: 'L2', nonce: 3 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 4, endLine: 4 },
        nonce: 3,
      }),
    )

    // Non-matching fragment forwards unchanged to TextFileView for line-range fallback.
    setTarget({ fragment: 'L1-L3', nonce: 4 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({ fragment: 'L1-L3', nonce: 4 }),
    )

    // Single-quoted and unquoted HTML id/name attributes also resolve in Source mode.
    const mixedQuotes = new TextEncoder().encode([
      '<div id=\'single-quoted\'>one</div>',
      '<section id=bare-id>two</section>',
    ].join('\n'))
    const [mixedTarget, setMixedTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'single-quoted', nonce: 5 })
    cleanup()
    render(() => (
      <HtmlFileView
        bytes={mixedQuotes}
        totalSize={mixedQuotes.length}
        filePath="/work/mixed.html"
        visible
        navigationTarget={mixedTarget()}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 1, endLine: 1 },
        nonce: 5,
      }),
    )
    setMixedTarget({ fragment: 'bare-id', nonce: 6 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 2, endLine: 2 },
        nonce: 6,
      }),
    )

    // Custom data-id / data-name attributes must not shadow real id/name attributes or line numbers.
    const dataAttrs = new TextEncoder().encode([
      '<div data-id="L2" data-name="summary">custom</div>',
      '<p>line two</p>',
      '<section id="summary">real summary</section>',
    ].join('\n'))
    const [dataTarget, setDataTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L2', nonce: 7 })
    cleanup()
    render(() => (
      <HtmlFileView
        bytes={dataAttrs}
        totalSize={dataAttrs.length}
        filePath="/work/data.html"
        visible
        navigationTarget={dataTarget()}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({ fragment: 'L2', nonce: 7 }),
    )
    setDataTarget({ fragment: 'summary', nonce: 8 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 3, endLine: 3 },
        nonce: 8,
      }),
    )

    // Already-decoded fragments starting with '#' or containing literal '%XX' must not be double-stripped or double-decoded.
    const literalFragHtml = new TextEncoder().encode([
      '<div>top</div>',
      '<section id="summary">plain summary</section>',
      '<div id="#L2">literal hash L2</div>',
      '<p id="a%20b">literal percent</p>',
    ].join('\n'))
    const [literalTarget, setLiteralTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: '#L2', nonce: 9 })
    cleanup()
    render(() => (
      <HtmlFileView
        bytes={literalFragHtml}
        totalSize={literalFragHtml.length}
        filePath="/work/literal.html"
        visible
        navigationTarget={literalTarget()}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 3, endLine: 3 },
        nonce: 9,
      }),
    )
    setLiteralTarget({ fragment: '#summary', nonce: 10 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({ fragment: '#summary', nonce: 10 }),
    )
    setLiteralTarget({ fragment: 'a%20b', nonce: 11 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 4, endLine: 4 },
        nonce: 11,
      }),
    )
    // Comments, scripts, prose, and non-anchor `name` attributes must not shadow real anchors, while HTML entities decode.
    const parse5Html = new TextEncoder().encode([
      '<!-- id="summary" -->',
      '<script>const id = "L2"</script>',
      '<meta name="summary" content="x">',
      '<p>Use id="summary" in HTML</p>',
      '<section id="summary">real summary</section>',
      '<div id="a&amp;b">entity anchor</div>',
    ].join('\n'))
    const [parse5Target, setParse5Target] = createSignal<FileNavigationTarget | undefined>({ fragment: 'summary', nonce: 12 })
    cleanup()
    render(() => (
      <HtmlFileView
        bytes={parse5Html}
        totalSize={parse5Html.length}
        filePath="/work/parse5.html"
        visible
        navigationTarget={parse5Target()}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 5, endLine: 5 },
        nonce: 12,
      }),
    )
    setParse5Target({ fragment: 'L2', nonce: 13 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({ fragment: 'L2', nonce: 13 }),
    )
    setParse5Target({ fragment: 'a&b', nonce: 14 })
    expect(screen.getByLabelText('File source')).toHaveAttribute(
      'data-nav-target',
      JSON.stringify({
        lineRange: { startLine: 6, endLine: 6 },
        nonce: 14,
      }),
    )
  })

  it('resets stale preview handle on hide/show, jumps to ready #id, switches immediately on pure lineRange or source-only <a name>, and guards duplicate nonces', () => {
    const html = new TextEncoder().encode('<section id="summary">Summary</section>\n<a name="legacy">Legacy</a>\n<p>Line three</p>')
    const [visible, setVisible] = createSignal(true)
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
    const onConsumed = vi.fn((_nonce: number) => setTarget(undefined))

    render(() => (
      <HtmlFileView
        bytes={html}
        totalSize={html.length}
        filePath="/work/doc.html"
        visible={visible()}
        navigationTarget={target()}
        onNavigationConsumed={onConsumed}
      />
    ))

    // Starts in Preview; emit an initial ready handle.
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
    const staleScrollToId = vi.fn(() => true)
    latestOnAnchorHandle?.({ status: 'ready', scrollToId: staleScrollToId })

    // Hide, then re-show in the same batch as a fresh navigationTarget:
    // the stale handle must NOT be invoked before a fresh ready handle arrives.
    setVisible(false)
    batch(() => {
      setVisible(true)
      setTarget({ fragment: 'summary', nonce: 1 })
    })
    expect(staleScrollToId).not.toHaveBeenCalled()
    expect(onConsumed).not.toHaveBeenCalled()

    // Fresh ready handle resolves `#summary` and consumes without switching to Source.
    const freshScrollToId = vi.fn((frag: string) => frag === 'summary')
    latestOnAnchorHandle?.({ status: 'ready', scrollToId: freshScrollToId })
    expect(freshScrollToId).toHaveBeenCalledWith('summary')
    expect(onConsumed).toHaveBeenCalledWith(1)
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()

    // Missing fragment warns and consumes while staying in Preview.
    setTarget({ fragment: 'missing', nonce: 2 })
    expect(showWarnToastMock).toHaveBeenCalledWith('Anchor "#missing" not found')
    expect(onConsumed).toHaveBeenCalledWith(2)
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()

    // Source-only `<a name="legacy">` switches to Source instead of warning `Anchor not found`,
    // and reuses the single parse5 lookup instead of parsing the HTML document twice.
    parse5CallCount = 0
    setTarget({ fragment: 'legacy', nonce: 3 })
    expect(showWarnToastMock).toHaveBeenCalledTimes(1)
    expect(onConsumed).not.toHaveBeenCalledWith(3)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(latestTextTarget).toEqual({
      lineRange: { startLine: 2, endLine: 2 },
      nonce: 3,
    })
    expect(parse5CallCount).toBe(1)

    // Pure `lineRange` target in Preview switches to Source immediately even while handle is `'loading'`.
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    setTarget({
      lineRange: { startLine: 3, endLine: 3 },
      nonce: 4,
    })
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(latestTextTarget).toEqual({
      lineRange: { startLine: 3, endLine: 3 },
      nonce: 4,
    })

    // Line-range fragment miss switches to Source WITHOUT consuming prematurely and forwards to TextFileView.
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    latestOnAnchorHandle?.({ status: 'ready', scrollToId: freshScrollToId })
    setTarget({ fragment: 'L2', nonce: 5 })
    expect(onConsumed).not.toHaveBeenCalledWith(5)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(latestTextTarget).toEqual({ fragment: 'L2', nonce: 5 })
  })

  it('opens directly in Source without mounting ArtifactHtmlPreview when given a pure lineRange target', () => {
    const html = new TextEncoder().encode('<p>Line 1</p>\n<p>Line 2</p>')
    render(() => (
      <HtmlFileView
        bytes={html}
        totalSize={html.length}
        filePath="/work/doc.html"
        visible
        navigationTarget={{
          lineRange: { startLine: 2, endLine: 2 },
          nonce: 1,
        }}
      />
    ))
    expect(previewMountCount).toBe(0)
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    expect(latestTextTarget).toEqual({
      lineRange: { startLine: 2, endLine: 2 },
      nonce: 1,
    })
  })

  it('forwards controlled mode changes and readiness prop to ArtifactHtmlPreview', () => {
    const html = new TextEncoder().encode('<p>Hello</p>')
    const onModeChange = vi.fn()
    const scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
    const [mode, setMode] = createSignal<'source' | 'preview'>('source')
    render(() => (
      <HtmlFileView
        bytes={html}
        totalSize={html.length}
        filePath="/work/preview.html"
        visible
        mode={mode()}
        onModeChange={(next) => {
          onModeChange(next)
          setMode(next)
        }}
        readiness={scope}
      />
    ))

    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(onModeChange).toHaveBeenCalledExactlyOnceWith('preview')
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
  })

  it('mounts SelectionQuotePopover and FloatingCommentOverlay in preview mode and defers anchor reporting/focus until onStaticMount', () => {
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      writable: true,
      value: () => [new DOMRect(20, 40, 120, 18)],
    })
    let selectionSpy: { mockRestore: () => void } | undefined
    const html = new TextEncoder().encode('<p>Preview fixture</p>')
    const quoteDraft = create(ReviewDraftCommentSchema, {
      id: 'q-html-1',
      workspaceId: 'ws-1',
      body: 'Clarify HTML preview.',
      quotedHunk: 'Preview fixture',
      anchor: {
        target: {
          case: 'fileQuote',
          value: {
            filePath: '/work/report.html',
            workingDir: '/work',
            quoteExact: 'Preview fixture',
            quotePrefix: '<p>',
            quoteSuffix: '</p>',
          },
        },
      },
    })
    const missingDraft = create(ReviewDraftCommentSchema, {
      id: 'q-html-missing',
      workspaceId: 'ws-1',
      body: 'Stale anchor note.',
      quotedHunk: 'Removed sentence',
      anchor: {
        target: {
          case: 'fileQuote',
          value: {
            filePath: '/work/report.html',
            workingDir: '/work',
            quoteExact: 'Removed sentence',
          },
        },
      },
    })
    const startComment = vi.fn(() => true)
    const selectionComment: () => SelectionComment | undefined = () => ({
      disabledReason: () => undefined,
      start: startComment,
    })
    const [highlightedId, setHighlightedId] = createSignal<string | undefined>('q-html-missing')
    const onHighlightedHandled = vi.fn(() => setHighlightedId(undefined))
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const fakeStore = {
      reportOverlayAnchors,
      clearOverlayAnchors,
    } as unknown as DraftCommentsStore

    try {
      render(() => (
        <DraftCommentsContext.Provider value={fakeStore}>
          <SelectionCommentContext.Provider value={selectionComment}>
            <FileViewerCommentsContext.Provider
              value={{
                workerId: () => 'w-1',
                shownView: shownFileView('working'),
                draftComments: () => [quoteDraft, missingDraft],
                highlightedCommentId: highlightedId,
                onHighlightedCommentHandled: onHighlightedHandled,
              }}
            >
              <HtmlFileView
                bytes={html}
                totalSize={html.length}
                filePath="/work/report.html"
                visible
                selectionDestination={{
                  title: 'Agent',
                  insert: () => true,
                  formatSourcePath: p => p,
                }}
              />
            </FileViewerCommentsContext.Provider>
          </SelectionCommentContext.Provider>
        </DraftCommentsContext.Provider>
      ))

      // FloatingCommentOverlay mounts in preview mode and resolves the matched quote rect.
      expect(screen.getAllByTestId('floating-comment-pin')).toHaveLength(2)
      expect(screen.getByTestId('floating-comment-rect')).toBeInTheDocument()

      // Before onStaticMount fires, previewMountVersion is 0 so unresolved focus & anchor-moved reporting wait.
      expect(reportOverlayAnchors).not.toHaveBeenCalled()
      expect(onHighlightedHandled).not.toHaveBeenCalled()

      // SelectionQuotePopover is mounted in preview mode: selecting text shows Comment action.
      const output = screen.getByRole('status')
      const textNode = output.firstChild!
      const range = document.createRange()
      range.setStart(textNode, 3)
      range.setEnd(textNode, 18)
      range.getClientRects = () => [new DOMRect(20, 40, 120, 18)] as unknown as DOMRectList
      range.getBoundingClientRect = () => new DOMRect(20, 40, 120, 18)
      selectionSpy = vi.spyOn(window, 'getSelection').mockReturnValue({
        isCollapsed: false,
        rangeCount: 1,
        anchorNode: textNode,
        anchorOffset: 3,
        focusNode: textNode,
        focusOffset: 18,
        toString: () => 'Preview fixture',
        getRangeAt: () => range,
        removeAllRanges: vi.fn(),
      } as unknown as Selection)
      fireEvent(document, new Event('selectionchange'))
      fireEvent.mouseUp(output)
      const commentBtn = screen.getByRole('button', { name: 'Comment' })
      fireEvent.click(commentBtn)
      expect(startComment).toHaveBeenCalledWith(expect.objectContaining({
        anchor: expect.objectContaining({
          target: {
            case: 'fileQuote',
            value: expect.objectContaining({
              quoteExact: 'Preview fixture',
            }),
          },
        }),
      }))

      // Once onStaticMount fires, contentReady becomes true: overlay reports anchor states and consumes deferred focus.
      latestOnStaticMount?.(output)
      expect(reportOverlayAnchors).toHaveBeenCalled()
      const states = reportOverlayAnchors.mock.calls.at(-1)?.[1] as ReadonlyMap<string, boolean> | undefined
      expect(states?.get('q-html-1')).toBe(false)
      expect(states?.get('q-html-missing')).toBe(true)
      expect(onHighlightedHandled).toHaveBeenCalledOnce()
    }
    finally {
      selectionSpy?.mockRestore()
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    }
  })
})
