import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { ReviewCommentAnchorSchema, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { createDraftCommentsStore, DraftCommentsContext } from '~/stores/draftComments.store'
import { createUnsavedComment, useUnsavedComment } from '~/stores/unsavedComments'
import { deferred } from '~/test-support/async'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { pasteEvent } from '~/test-support/pasteEvent'
import { FloatingCommentOverlay } from './FloatingCommentOverlay'

function makeFakeStore(overrides: Partial<DraftCommentsStore> = {}): DraftCommentsStore {
  return fakeDraftCommentsStore(overrides)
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
    setCompletionMentionsProviderForTests(undefined)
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

  describe('a new comment when the layout builds the overlay again', () => {
    const target = { anchor: makeQuoteComment().anchor!, quotedHunk: 'target phrase' } as SelectionCommentTarget
    const onSave = vi.fn<(body: string, attachments: readonly FileAttachment[]) => Promise<boolean>>()
    const mount = (store: DraftCommentsStore) => render(() => {
      const unsaved = useUnsavedComment<SelectionCommentTarget>(store.unsavedComments, () => ({ kind: 'new', tabId: 'agent' }))
      return (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={store}>
            <button type="button" onClick={() => unsaved().open(target)}>Comment</button>
            <FloatingCommentOverlay
              container={() => undefined}
              workerId={() => 'w-1'}
              comments={() => []}
              pendingTarget={() => unsaved().target()}
              pendingDraft={unsaved()}
              onSavePending={onSave}
            />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      )
    })
    const field = () => waitFor(() => {
      const found = screen.getByTestId('draft-comment-editor').querySelector<HTMLElement>('[contenteditable="true"]')
      expect(found).toBeTruthy()
      return found!
    })
    const unsavedOf = (store: DraftCommentsStore) => store.unsavedComments.acquire<SelectionCommentTarget>({ kind: 'new', tabId: 'agent' })
    beforeEach(() => void onSave.mockReset())

    it('keeps its text', async () => {
      const store = makeFakeStore()
      const first = mount(store)
      fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
      const editor = await field()
      editor.dispatchEvent(pasteEvent({ data: { 'text/plain': 'Name this limit.' } }))
      // A new editor takes text a moment before it can report it.
      await waitFor(() => expect(unsavedOf(store).body()).toBe('Name this limit.'))
      first.unmount()

      mount(store)
      expect(await field()).toHaveTextContent('Name this limit.')
      fireEvent.click(screen.getByTestId('draft-comment-cancel'))
      fireEvent.click(screen.getByTestId('draft-comment-discard'))
      expect(screen.queryByTestId('floating-comment-popover')).not.toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
      expect(await field()).toHaveTextContent('')
    })

    it('closes with Escape, asks first when it has text, and leaves the key to a menu', async () => {
      // The editor is in a popover of its own, which must not count as an open menu.
      mount(makeFakeStore())
      const comment = () => fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
      const press = (editor: HTMLElement) => fireEvent.keyDown(editor, { key: 'Escape' })
      comment()
      const empty = await field()
      expect(screen.getByTestId('floating-comment-popover').matches(':popover-open')).toBe(true)
      press(empty)
      expect(screen.queryByTestId('floating-comment-popover')).toBeNull()

      comment()
      const editor = await field()
      editor.dispatchEvent(pasteEvent({ data: { 'text/plain': 'Name this limit.' } }))
      await waitFor(() => expect(screen.getByTestId('draft-comment-submit')).toBeEnabled())
      const menu = document.body.appendChild(document.createElement('div'))
      menu.setAttribute('popover', 'manual')
      menu.showPopover()
      press(editor)
      expect(screen.queryByTestId('draft-comment-discard-confirm')).toBeNull()
      menu.remove()
      press(editor)
      expect(screen.getByTestId('draft-comment-discard-confirm')).toBeInTheDocument()
    })

    it('keeps its save, and shows the failure', async () => {
      const save = deferred<boolean>()
      onSave.mockReturnValueOnce(save.promise)
      const store = makeFakeStore()
      unsavedOf(store).open(target, { body: 'Name this limit.' })
      const first = mount(store)
      fireEvent.click(screen.getByTestId('draft-comment-submit'))
      expect(onSave).toHaveBeenCalledExactlyOnceWith('Name this limit.', [])
      first.unmount()

      mount(store)
      expect(screen.getByTestId('draft-comment-submit')).toBeDisabled()
      fireEvent.click(screen.getByTestId('draft-comment-submit'))
      expect(onSave).toHaveBeenCalledOnce()
      save.reject(new Error('The Worker is offline.'))
      expect(await screen.findByRole('alert')).toHaveTextContent('The Worker is offline.')

      onSave.mockResolvedValueOnce(true)
      fireEvent.click(screen.getByTestId('draft-comment-submit'))
      await waitFor(() => expect(screen.queryByTestId('floating-comment-popover')).not.toBeInTheDocument())
      expect(onSave).toHaveBeenCalledTimes(2)
    })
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

  it('uses CSS.highlights for Light DOM ranges, keeps ShadowRoot fallback rects, uses top-layer popover="manual", and does not mutate content DOM', async () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    const highlightMap = new Map<string, { ranges: Range[] }>()
    const origCssDesc = Object.getOwnPropertyDescriptor(globalThis, 'CSS')
    const origHighlightDesc = Object.getOwnPropertyDescriptor(globalThis, 'Highlight')
    const origShowPopover = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'showPopover')
    const origHidePopover = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'hidePopover')
    const origMatches = HTMLElement.prototype.matches
    const openPopovers = new WeakSet<HTMLElement>()
    const showPopoverSpy = vi.fn(function (this: HTMLElement) {
      openPopovers.add(this)
    })
    const hidePopoverSpy = vi.fn(function (this: HTMLElement) {
      openPopovers.delete(this)
    })
    Object.defineProperty(HTMLElement.prototype, 'showPopover', {
      configurable: true,
      value: showPopoverSpy,
    })
    Object.defineProperty(HTMLElement.prototype, 'hidePopover', {
      configurable: true,
      value: hidePopoverSpy,
    })
    Object.defineProperty(HTMLElement.prototype, 'matches', {
      configurable: true,
      value(this: HTMLElement, selector: string): boolean {
        if (selector === ':popover-open')
          return openPopovers.has(this)
        return origMatches.call(this, selector)
      },
    })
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

    let lightPara!: HTMLParagraphElement
    let shadowHost!: HTMLDivElement
    let shadowRoot!: ShadowRoot
    let shadowPara!: HTMLParagraphElement
    const mutations: MutationRecord[] = []
    let lightObserver: MutationObserver | undefined
    let shadowObserver: MutationObserver | undefined

    try {
      const lightComment = makeQuoteComment('q-light', 'light phrase')
      const shadowComment = makeQuoteComment('q-shadow', 'shadow phrase')
      const store = makeFakeStore()
      const [contentVersion, setContentVersion] = createSignal(0)
      render(() => {
        const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
        return (
          <DraftCommentsContext.Provider value={store}>
            <div ref={setContainer} style={{ position: 'relative' }}>
              <p ref={lightPara}>Before light phrase after.</p>
              <div
                ref={(el) => {
                  shadowHost = el
                  shadowRoot = el.attachShadow({ mode: 'open' })
                  shadowPara = document.createElement('p')
                  shadowPara.textContent = 'Before shadow phrase after.'
                  shadowRoot.appendChild(shadowPara)
                  setContentVersion(v => v + 1)
                }}
              />
              <FloatingCommentOverlay
                container={container}
                workerId={() => 'w-1'}
                comments={() => [lightComment, shadowComment]}
                contentVersion={contentVersion}
              />
            </div>
          </DraftCommentsContext.Provider>
        )
      })

      const lightTextNodeBefore = lightPara.firstChild
      const shadowTextNodeBefore = shadowPara.firstChild
      lightObserver = new MutationObserver(recs => mutations.push(...recs))
      shadowObserver = new MutationObserver(recs => mutations.push(...recs))
      lightObserver.observe(lightPara, { childList: true, subtree: true, characterData: true, attributes: true })
      shadowObserver.observe(shadowRoot, { childList: true, subtree: true, characterData: true, attributes: true })

      // Light DOM range is registered in CSS.highlights; ShadowRoot range is NOT in CSS.highlights.
      expect(highlightMap.has('leapmux-draft-comment')).toBe(true)
      const registeredRanges = highlightMap.get('leapmux-draft-comment')!.ranges
      expect(registeredRanges).toHaveLength(1)
      expect(registeredRanges[0]!.toString()).toBe('light phrase')

      // Fallback rect renders ONLY for the ShadowRoot quote, not for the Light DOM quote.
      const fallbackRects = screen.getAllByTestId('floating-comment-rect')
      expect(fallbackRects).toHaveLength(1)
      expect(shadowHost.shadowRoot).toBe(shadowRoot)

      // Opening a pin renders the top-layer popover="manual" and calls showPopover().
      const pins = screen.getAllByTestId('floating-comment-pin')
      expect(pins).toHaveLength(2)
      fireEvent.click(pins[0]!)
      const popover = screen.getByTestId('floating-comment-popover')
      expect(popover).toHaveAttribute('popover', 'manual')
      expect(showPopoverSpy).toHaveBeenCalled()

      // Closing the popover hides it cleanly.
      fireEvent.keyDown(document, { key: 'Escape' })
      expect(screen.queryByTestId('floating-comment-popover')).toBeNull()

      // Content nodes in Light DOM and ShadowRoot suffered zero DOM mutations.
      await Promise.resolve()
      expect(mutations).toHaveLength(0)
      expect(lightPara.childNodes).toHaveLength(1)
      expect(lightPara.firstChild).toBe(lightTextNodeBefore)
      expect(shadowPara.childNodes).toHaveLength(1)
      expect(shadowPara.firstChild).toBe(shadowTextNodeBefore)
    }
    finally {
      lightObserver?.disconnect()
      shadowObserver?.disconnect()
      Object.defineProperty(HTMLElement.prototype, 'matches', {
        configurable: true,
        writable: true,
        value: origMatches,
      })
      if (origShowPopover)
        Object.defineProperty(HTMLElement.prototype, 'showPopover', origShowPopover)
      else
        Reflect.deleteProperty(HTMLElement.prototype, 'showPopover')
      if (origHidePopover)
        Object.defineProperty(HTMLElement.prototype, 'hidePopover', origHidePopover)
      else
        Reflect.deleteProperty(HTMLElement.prototype, 'hidePopover')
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

  it('reports unresolved quote anchors to DraftCommentsStore when contentReady is true, clears on match or unmount, and suppresses while contentReady is false', () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    const missingQuote = makeQuoteComment('q-moved', 'vanished phrase')
    const wholeMessageComment = create(ReviewDraftCommentSchema, {
      id: 'q-whole',
      workspaceId: 'ws-1',
      body: 'General note on message.',
      anchor: {
        target: {
          case: 'chatMessage',
          value: {
            agentId: 'agent-1',
            agentTitle: 'Agent',
            messageSeq: 1n,
            messageId: 'm-1',
            quoteExact: '',
          },
        },
      },
    })

    const { store, disposeStore } = createRoot(dispose => ({
      store: createDraftCommentsStore({
        workspaceId: () => '',
        isWorkspaceArchived: () => false,
        tabs: () => [],
        activeTab: () => null,
        visibleAgentIds: () => new Set(),
        onlineWorkerIds: () => new Set(),
        acceptsComposerText: () => false,
        checkoutOf: () => '',
      }),
      disposeStore: dispose,
    }))

    const [ready, setReady] = createSignal(false)
    const [version, setVersion] = createSignal(0)
    let containerEl: HTMLDivElement | undefined

    try {
      const view = render(() => {
        const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
        return (
          <DraftCommentsContext.Provider value={store}>
            <div
              ref={(el) => {
                containerEl = el
                setContainer(el)
              }}
              style={{ position: 'relative' }}
            >
              <p>Initial unrelated text.</p>
              <FloatingCommentOverlay
                container={container}
                workerId={() => 'w-1'}
                comments={() => [missingQuote, wholeMessageComment]}
                contentVersion={version}
                contentReady={ready}
              />
            </div>
          </DraftCommentsContext.Provider>
        )
      })

      // While contentReady is false, unresolved quotes must NOT report moved.
      expect(store.isAnchorMoved('q-moved')).toBe(false)
      expect(store.isAnchorMoved('q-whole')).toBe(false)

      // Once contentReady becomes true, unresolved quote reports moved; non-quote anchor stays false.
      setReady(true)
      expect(store.isAnchorMoved('q-moved')).toBe(true)
      expect(store.isAnchorMoved('q-whole')).toBe(false)

      // When matching text appears and contentVersion bumps, moved clears to false.
      const p = document.createElement('p')
      p.textContent = 'Before vanished phrase after.'
      containerEl!.appendChild(p)
      setVersion(v => v + 1)
      expect(store.isAnchorMoved('q-moved')).toBe(false)

      // When text disappears again, moved returns to true, then clears to false on unmount.
      p.remove()
      setVersion(v => v + 1)
      expect(store.isAnchorMoved('q-moved')).toBe(true)

      view.unmount()
      expect(store.isAnchorMoved('q-moved')).toBe(false)
    }
    finally {
      disposeStore()
    }
  })

  it('defers consuming focusedCommentId while async content is not ready and opens once content resolves', () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    const comment = makeQuoteComment()
    const store = makeFakeStore()
    const onFocusedHandled = vi.fn()
    const [ready, setReady] = createSignal(false)
    const [version, setVersion] = createSignal(0)
    let containerEl: HTMLDivElement | undefined

    render(() => {
      const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
      return (
        <DraftCommentsContext.Provider value={store}>
          <div
            ref={(el) => {
              containerEl = el
              setContainer(el)
            }}
            style={{ position: 'relative' }}
          >
            <FloatingCommentOverlay
              container={container}
              workerId={() => 'w-1'}
              comments={() => [comment]}
              contentVersion={version}
              contentReady={ready}
              focusedCommentId={() => 'q-1'}
              onFocusedCommentHandled={onFocusedHandled}
            />
          </div>
        </DraftCommentsContext.Provider>
      )
    })

    // While contentReady is false and the quote is unresolved, focus must stay deferred.
    expect(onFocusedHandled).not.toHaveBeenCalled()
    expect(screen.queryByTestId('floating-comment-popover')).toBeNull()

    // Once async content renders and contentVersion/contentReady update, scroll/open & consume once.
    const p = document.createElement('p')
    p.textContent = 'Before target phrase after.'
    containerEl!.prepend(p)
    setVersion(1)
    setReady(true)

    expect(screen.getByTestId('floating-comment-popover')).toBeInTheDocument()
    expect(onFocusedHandled).toHaveBeenCalledOnce()
  })

  it('preserves pin DOM identity across contentVersion bumps, keeps jump highlight after onFocusedCommentHandled, and clamps negative top coordinates', () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, -120, 90, 18)],
    })
    const comment = makeQuoteComment()
    const store = makeFakeStore()
    const [version, setVersion] = createSignal(0)
    const [focusedId, setFocusedId] = createSignal<string | undefined>(undefined)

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
              contentVersion={version}
              focusedCommentId={focusedId}
              onFocusedCommentHandled={() => setFocusedId(undefined)}
            />
          </div>
        </DraftCommentsContext.Provider>
      )
    })

    const initialPin = screen.getByTestId('floating-comment-pin')
    setVersion(1)
    expect(screen.getByTestId('floating-comment-pin')).toBe(initialPin)

    setFocusedId('q-1')
    const popover = screen.getByTestId('floating-comment-popover')
    expect(Number.parseInt(popover.style.top, 10)).toBeGreaterThanOrEqual(12)
    // Highlight remains active on the mounted card even after focusedCommentId was synchronously cleared.
    expect(screen.getByTestId('inline-comment-card').className).toContain('commentCardHighlighted')
    // Merged single header carries floating-comment-close inside the card header (no Collapse button).
    expect(screen.getByTestId('floating-comment-close')).toBeInTheDocument()
    expect(screen.queryByTestId('inline-comment-toggle-collapse')).toBeNull()
  })

  it('anchors pins inside the host right edge with horizontal collision offsets and positions the popover directly adjacent to the clicked pin using its actual height', () => {
    const firstComment = makeQuoteComment('q-1', 'first phrase')
    const secondComment = makeQuoteComment('q-2', 'second phrase')
    const store = makeFakeStore()

    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(80, 320, 110, 18)],
    })
    const origInnerHeight = window.innerHeight
    const origInnerWidth = window.innerWidth
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })

    try {
      render(() => {
        const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
        return (
          <DraftCommentsContext.Provider value={store}>
            <div
              ref={(el) => {
                vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(new DOMRect(20, 260, 680, 300))
                setContainer(el)
              }}
              style={{ position: 'relative' }}
            >
              <p>Before first phrase and second phrase after.</p>
              <FloatingCommentOverlay
                container={container}
                workerId={() => 'w-1'}
                comments={() => [firstComment, secondComment]}
              />
            </div>
          </DraftCommentsContext.Provider>
        )
      })

      const pins = screen.getAllByTestId('floating-comment-pin')
      expect(pins).toHaveLength(2)
      // Both pins anchor from the right edge (never mid-sentence via left) and offset cleanly when in the same vertical band.
      expect(pins[0]!.style.left).toBe('')
      expect(pins[0]!.style.right).toBe('6px')
      expect(pins[1]!.style.left).toBe('')
      expect(pins[1]!.style.right).toBe('32px')

      // Mock the clicked pin near y=675 (where a 96px popover fits 8px below, whereas a hardcoded 280px height would jump ~180px above).
      vi.spyOn(pins[0]!, 'getBoundingClientRect').mockReturnValue(new DOMRect(1080, 675, 24, 20))
      const origGetBoundingClientRect = HTMLElement.prototype.getBoundingClientRect
      vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
        if (this.getAttribute('data-testid') === 'floating-comment-popover')
          return new DOMRect(0, 0, 420, 96)
        return origGetBoundingClientRect.call(this)
      })

      fireEvent.click(pins[0]!)
      const popover = screen.getByTestId('floating-comment-popover')
      expect(popover.style.top).toBe('703px')
      expect(popover.style.left).toBe('684px')

      // Active highlight rect receives highlightRectActive class while open.
      const rects = screen.getAllByTestId('floating-comment-rect')
      expect(rects[0]!.className).toContain('highlightRectActive')
      expect(rects[1]!.className).not.toContain('highlightRectActive')

      // When near the bottom edge (y=820), a 96px popover flips 8px directly above the pin (820 - 96 - 8 = 716px).
      fireEvent.keyDown(document, { key: 'Escape' })
      vi.spyOn(pins[0]!, 'getBoundingClientRect').mockReturnValue(new DOMRect(1080, 820, 24, 20))
      fireEvent.click(pins[0]!)
      const flippedPopover = screen.getByTestId('floating-comment-popover')
      expect(flippedPopover.style.top).toBe('716px')
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: origInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: origInnerHeight })
    }
  })

  it('wraps colliding pins vertically when the host container is too narrow for horizontal stepping', () => {
    const firstComment = makeQuoteComment('q-narrow-1', 'first')
    const secondComment = makeQuoteComment('q-narrow-2', 'second')
    const store = makeFakeStore()

    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(10, 100, 30, 18)],
    })

    render(() => {
      const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
      return (
        <DraftCommentsContext.Provider value={store}>
          <div
            ref={(el) => {
              vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 80, 50, 120))
              setContainer(el)
            }}
            style={{ position: 'relative' }}
          >
            <p>first second</p>
            <FloatingCommentOverlay
              container={container}
              workerId={() => 'w-1'}
              comments={() => [firstComment, secondComment]}
            />
          </div>
        </DraftCommentsContext.Provider>
      )
    })

    const pins = screen.getAllByTestId('floating-comment-pin')
    expect(pins).toHaveLength(2)
    expect(pins[0]!.style.right).toBe('6px')
    expect(pins[1]!.style.right).toBe('6px')
    expect(Number.parseInt(pins[1]!.style.top, 10) - Number.parseInt(pins[0]!.style.top, 10)).toBe(22)
  })

  it('inserts a clicked CompletionPopover option inside FloatingCommentOverlay without dismissing the overlay', async () => {
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(40, 60, 90, 18)],
    })
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_float', label: 'Overlay Guide' },
    ])
    const store = makeFakeStore()
    const onSavePending = vi.fn(async () => true)
    const newComment = createUnsavedComment<SelectionCommentTarget>()
    newComment.open({
      anchor: create(ReviewCommentAnchorSchema, {
        target: {
          case: 'fileQuote',
          value: {
            filePath: 'README.md',
            workingDir: '/repo',
            quoteExact: 'target phrase',
            quotePrefix: 'Before ',
            quoteSuffix: ' after.',
          },
        },
      }),
      quotedHunk: 'target phrase',
    } as SelectionCommentTarget)

    render(() => {
      const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
      return (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={store}>
            <div ref={setContainer} style={{ position: 'relative' }}>
              <p>Before target phrase after.</p>
              <FloatingCommentOverlay
                container={container}
                workerId={() => 'w-1'}
                comments={() => [makeQuoteComment()]}
                pendingTarget={newComment.target}
                pendingDraft={newComment}
                onSavePending={onSavePending}
              />
            </div>
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      )
    })

    const overlayPopover = await screen.findByTestId('floating-comment-popover')
    const completionPopover = screen.getByTestId('completion-popover')
    expect(overlayPopover.contains(completionPopover)).toBe(true)

    const editorHost = screen.getByTestId('draft-comment-editor')
    const pm = await waitFor(() => {
      const el = editorHost.querySelector<HTMLElement>('.ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })
    pm.focus()
    const paste = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(paste, 'clipboardData', {
      value: {
        getData: (mime: string) => (mime === 'text/plain' ? 'See @Over' : ''),
        items: [],
        files: [],
        types: ['text/plain'],
      },
    })
    pm.dispatchEvent(paste)

    const option = await screen.findByRole('option', { name: /Overlay Guide/ })
    fireEvent.mouseDown(option)
    fireEvent.click(option)

    expect(newComment.target()).toBeDefined()
    expect(screen.getByTestId('floating-comment-popover')).toBeInTheDocument()
    await waitFor(() => expect(pm.textContent).toContain('Overlay Guide'))

    // Also verify edit mode on an open pin (where capture-phase document mousedown outside-click guard is active).
    const pinView = render(() => {
      const [container, setContainer] = createSignal<HTMLDivElement | undefined>(undefined)
      return (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={store}>
            <div ref={setContainer} style={{ position: 'relative' }}>
              <p>Before target phrase after.</p>
              <FloatingCommentOverlay
                container={container}
                workerId={() => 'w-1'}
                comments={() => [makeQuoteComment('q-edit', 'target phrase')]}
              />
            </div>
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      )
    })
    const pins = pinView.getAllByTestId('floating-comment-pin')
    fireEvent.click(pins[pins.length - 1]!)
    await settleWorkerReplies()
    const editBtn = await screen.findByTestId('inline-comment-edit')
    fireEvent.click(editBtn)
    const editPm = await waitFor(() => {
      const allPopovers = screen.getAllByTestId('floating-comment-popover')
      const el = allPopovers[allPopovers.length - 1]!.querySelector<HTMLElement>('[data-testid="draft-comment-editor"] .ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })
    editPm.focus()
    const editPaste = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(editPaste, 'clipboardData', {
      value: {
        getData: (mime: string) => (mime === 'text/plain' ? ' @Over' : ''),
        items: [],
        files: [],
        types: ['text/plain'],
      },
    })
    editPm.dispatchEvent(editPaste)
    const editOption = await screen.findByRole('option', { name: /Overlay Guide/ })
    fireEvent.mouseDown(editOption)
    fireEvent.click(editOption)
    await waitFor(() => expect(editPm.textContent).toContain('Overlay Guide'))
    expect(screen.getAllByTestId('floating-comment-popover').length).toBeGreaterThanOrEqual(2)
  })
})
