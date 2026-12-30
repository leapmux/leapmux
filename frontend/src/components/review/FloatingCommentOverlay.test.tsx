import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { FloatingCommentOverlay } from './FloatingCommentOverlay'

function makeFakeStore(overrides: Partial<DraftCommentsStore> = {}): DraftCommentsStore {
  return {
    allDrafts: () => [],
    draftCount: () => 0,
    draftsForFile: () => [],
    draftsForArtifact: () => [],
    draftsForChat: () => [],
    offlineDraftWorkers: () => [],
    participatingWorkers: () => new Set(),
    getAttachment: vi.fn(),
    addComment: vi.fn(),
    updateComment: vi.fn(),
    deleteComment: vi.fn(),
    writableAgents: () => [],
    selectedTargetAgentId: () => undefined,
    setSelectedTargetAgentId: vi.fn(),
    resolvedTargetAgent: () => undefined,
    unsupportedAttachmentsFor: () => [],
    sending: () => false,
    sendDrafts: vi.fn(),
    refresh: vi.fn(),
    clearAll: vi.fn(),
    ...overrides,
  } as unknown as DraftCommentsStore
}

function makeQuoteComment(id = 'q-1', exact = 'target phrase') {
  return create(ReviewDraftCommentSchema, {
    id,
    workspaceId: 'ws-1',
    body: 'Clarify this sentence.',
    quotedHunk: exact,
    anchor: {
      target: {
        case: 'fileQuote',
        value: {
          filePath: 'README.md',
          workingDir: '/repo',
          quoteExact: exact,
          quotePrefix: 'Before ',
          quoteSuffix: ' after.',
        },
      },
    },
  })
}

describe('FloatingCommentOverlay', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    Reflect.deleteProperty(Range.prototype, 'getClientRects')
  })

  it('falls back to translucent rect overlays when CSS.highlights is unavailable and marks pin/popover with isolation attributes', async () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    const comment = makeQuoteComment()
    const store = makeFakeStore()

    render(() => {
      const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
      return (
        <DraftCommentsContext.Provider value={store}>
          <div ref={setContainer} style={{ position: 'relative' }}>
            <p>Before target phrase after.</p>
            <FloatingCommentOverlay
              container={container}
              workerId={() => 'w-1'}
              comments={() => [comment]}
            />
          </div>
        </DraftCommentsContext.Provider>
      )
    })

    const rect = screen.getByTestId('floating-comment-rect')
    expect(rect).toBeInTheDocument()

    const pin = screen.getByTestId('floating-comment-pin')
    expect(pin).toHaveAttribute('data-inline-comment-overlay', '')
    expect(pin).toHaveAttribute('data-selection-skip', '')
    expect(pin).toHaveAttribute('data-no-tap-select', '')

    // Clicking the pin opens the frosted popover with isolation attributes.
    fireEvent.click(pin)
    const popover = screen.getByTestId('floating-comment-popover')
    expect(popover).toBeInTheDocument()
    expect(popover).toHaveAttribute('data-inline-comment-overlay', '')
    expect(popover).toHaveAttribute('data-selection-skip', '')
    expect(popover).toHaveAttribute('data-no-tap-select', '')
    await settleWorkerReplies()
    await waitFor(() => {
      expect(screen.getByTestId('inline-comment-body')).toHaveTextContent('Clarify this sentence.')
    })

    // Escape closes the view popover.
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(screen.queryByTestId('floating-comment-popover')).toBeNull()
  })

  it('opens the popover automatically for pendingTarget and focusedCommentId', () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    const comment = makeQuoteComment()
    const store = makeFakeStore()
    const onFocusedHandled = vi.fn()

    render(() => {
      const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
      return (
        <DraftCommentsContext.Provider value={store}>
          <div ref={setContainer} style={{ position: 'relative' }}>
            <p>Before target phrase after.</p>
            <FloatingCommentOverlay
              container={container}
              workerId={() => 'w-1'}
              comments={() => [comment]}
              focusedCommentId={() => 'q-1'}
              onFocusedCommentHandled={onFocusedHandled}
            />
          </div>
        </DraftCommentsContext.Provider>
      )
    })

    expect(screen.getByTestId('floating-comment-popover')).toBeInTheDocument()
    expect(onFocusedHandled).toHaveBeenCalledOnce()
  })

  it('uses CSS.highlights for Light DOM ranges when available and keeps ShadowRoot fallback rects', () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    const highlightMap = new Map<string, unknown>()
    const origCssDesc = Object.getOwnPropertyDescriptor(globalThis, 'CSS')
    const origHighlightDesc = Object.getOwnPropertyDescriptor(globalThis, 'Highlight')
    Object.defineProperty(globalThis, 'CSS', {
      configurable: true,
      value: {
        escape: (v: string) => v,
        highlights: highlightMap,
      },
    })
    Object.defineProperty(globalThis, 'Highlight', {
      configurable: true,
      value: class FakeHighlight {
        ranges: Range[]
        constructor(...ranges: Range[]) {
          this.ranges = ranges
        }
      },
    })

    try {
      const comment = makeQuoteComment()
      const store = makeFakeStore()
      render(() => {
        const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
        return (
          <DraftCommentsContext.Provider value={store}>
            <div ref={setContainer} style={{ position: 'relative' }}>
              <p>Before target phrase after.</p>
              <FloatingCommentOverlay
                container={container}
                workerId={() => 'w-1'}
                comments={() => [comment]}
              />
            </div>
          </DraftCommentsContext.Provider>
        )
      })

      expect(highlightMap.has('leapmux-draft-comment')).toBe(true)
      // Light DOM uses CSS.highlights without duplicate fallback rects.
      expect(screen.queryByTestId('floating-comment-rect')).toBeNull()
    }
    finally {
      if (origCssDesc)
        Object.defineProperty(globalThis, 'CSS', origCssDesc)
      else
        Reflect.deleteProperty(globalThis, 'CSS')
      if (origHighlightDesc)
        Object.defineProperty(globalThis, 'Highlight', origHighlightDesc)
      else
        Reflect.deleteProperty(globalThis, 'Highlight')
    }
  })
})
