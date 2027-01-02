import type { SelectionComment, SelectionCommentInput, SelectionCommentResult } from './selectionComment'
import type { SelectedLineExcerpt } from './SelectionQuotePopover'
import type { SelectionSideChat, SideChatSelection } from './selectionSideChat'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { resolveArtifactCommentTarget, resolveArtifactQuoteContext } from '~/components/artifacts/artifactQuoteContext'
import { createChatCommentTargetResolver } from '~/components/chat/chatCommentTarget'
import {
  createFileDiffCommentTargetResolver,
  createFileLinesCommentTargetResolver,
  createFileQuoteCommentTargetResolver,
} from '~/components/fileviewer/fileCommentTargets'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { deferred, flush } from '~/test-support/async'
import { hoverForTooltip, stubRect } from '~/test-support/clipStub'
import { pointerEvent } from '~/test-support/pointer'
import { createComposedSelectionStub, mountPierreShadow } from '~/test-support/shadowDomQueries'
import { createMockVisualViewport } from '~/test-support/visualViewportStub'
import { SelectionCommentContext } from './selectionComment'
import { selectElement } from './selectionIntent'
import { SelectionQuotePopover } from './SelectionQuotePopover'
import { SelectionSideChatContext } from './selectionSideChat'
import { PLATFORM_MENU_BAND_PX } from './selectionToolbarPlacement'

// `~/lib/clipboard` announces a failed write itself. Mocked here so the copy
// tests can assert that the user was told, and so the real helper does not
// reach for a toast host that jsdom has not installed.
const showWarnToast = vi.hoisted(() => vi.fn())
const showWarnToastWithLoggedCause = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({ showWarnToast, showWarnToastWithLoggedCause }))

const originalGetSelection = window.getSelection

/**
 * Stand in for the platform's Selection.
 *
 * A default range comes with it, carrying the same text. `selectionInside` (see
 * ~/lib/textSelection.ts) reads the RANGE's text rather than the selection's,
 * because only the range's is independent of `user-select` -- so a mock that
 * answers `toString` alone reads as live to the component and as empty to the
 * predicate. A case that needs geometry overrides `getRangeAt` itself.
 */
function mockSelection(selection: Partial<Selection> | null): void {
  const text = selection
    ? String(selection.toString?.() ?? '')
    : ''
  const withRange = selection && {
    rangeCount: 1,
    getRangeAt: () => ({
      toString: () => text,
      commonAncestorContainer: selection.anchorNode ?? document.body,
    }) as unknown as Range,
    ...selection,
  }
  vi.spyOn(window, 'getSelection').mockReturnValue(withRange as Selection | null)
}

function destination(insert: (markdown: string) => boolean | void) {
  return {
    title: 'Review agent',
    insert: (markdown: string) => insert(markdown) !== false,
    formatSourcePath: (path: string) => path,
  }
}

describe('selection quote popover', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    Object.defineProperty(window, 'getSelection', {
      configurable: true,
      value: originalGetSelection,
    })
  })

  it('reports active and cleared selections inside its content', () => {
    const onSelectionActiveChange = vi.fn()
    render(() => (
      <SelectionQuotePopover
        destination={destination(vi.fn())}
        onSelectionActiveChange={onSelectionActiveChange}
      >
        <p data-testid="selectable">selected text</p>
      </SelectionQuotePopover>
    ))
    const textNode = screen.getByTestId('selectable').firstChild!

    mockSelection({
      isCollapsed: false,
      anchorNode: textNode,
      focusNode: textNode,
      toString: () => 'selected text',
    })
    fireEvent(document, new Event('selectionchange'))

    mockSelection({
      isCollapsed: true,
      anchorNode: textNode,
      focusNode: textNode,
      toString: () => '',
    })
    fireEvent(document, new Event('selectionchange'))

    expect(onSelectionActiveChange).toHaveBeenNthCalledWith(1, true)
    expect(onSelectionActiveChange).toHaveBeenNthCalledWith(2, false)
  })

  // The wrapper is where the multi-tap gesture lives, because it IS the prose:
  // the chat transcript and both file views mount it around the text a reader is
  // allowed to select. See ~/lib/tapSelect.ts.
  describe('the finger gesture it hosts', () => {
    const TEXT = 'the quick brown fox'

    /** jsdom has no layout, so the two things layout would answer are supplied. */
    function withLayout(node: Text, rect = {
      left: 10,
      right: 90,
      top: 40,
      bottom: 60,
    }) {
      document.caretPositionFromPoint = ((x: number) => ({
        offsetNode: node,
        offset: Math.max(0, Math.min(Math.round(x), node.data.length)),
        getClientRect: () => null,
      })) as unknown as typeof document.caretPositionFromPoint
      Object.defineProperty(Range.prototype, 'getClientRects', {
        configurable: true,
        value: () => [
          { ...rect, width: rect.right - rect.left, height: rect.bottom - rect.top },
        ],
      })
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
        cb(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    }

    function doubleTap(el: Element, x: number) {
      for (let tap = 0; tap < 2; tap++) {
        el.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x, y: 50 }))
        el.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x, y: 50 }))
      }
    }

    afterEach(() => {
      Reflect.deleteProperty(document, 'caretPositionFromPoint')
      Reflect.deleteProperty(Range.prototype, 'getClientRects')
      window.getSelection()?.removeAllRanges()
    })

    // The toolbar can reach over another tile or the sidebar, and a `z-index` inside a tile ends at the tile.
    it('shows the toolbar in the top layer', () => {
      render(() => (
        <SelectionQuotePopover destination={destination(vi.fn())}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      withLayout(screen.getByTestId('selectable').firstChild as Text)
      doubleTap(screen.getByTestId('selectable'), 6)
      const toolbar = screen.getByTestId('quote-selection-popover')
      expect(toolbar).toHaveAttribute('popover', 'manual')
      expect(toolbar.matches(':popover-open')).toBe(true)
    })

    it('selects a word and offers to copy or quote it', () => {
      render(() => (
        <SelectionQuotePopover destination={destination(vi.fn())}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)

      doubleTap(paragraph, TEXT.indexOf('brown') + 2)

      expect(window.getSelection()?.toString()).toBe('brown')
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
    })

    it('keeps the toolbar below a wrapped paragraph from the first frame of a triple tap', () => {
      vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(pointer: coarse)' }))
      onTestFinished(() => {
        vi.unstubAllGlobals()
      })
      render(() => (
        <SelectionQuotePopover destination={destination(vi.fn())}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      const x = TEXT.indexOf('brown') + 2
      doubleTap(paragraph, x)
      expect(window.getSelection()?.toString()).toBe('brown')

      // The short second line ends to the left of the finger on the first line.
      const lastLine = new DOMRect(0, 64, x - 4, 20)
      Object.defineProperty(Range.prototype, 'getClientRects', {
        configurable: true,
        value: () => [
          new DOMRect(0, 40, 100, 20),
          lastLine,
        ],
      })
      const frames: FrameRequestCallback[] = []
      vi.mocked(window.requestAnimationFrame).mockImplementation(callback => frames.push(callback))
      paragraph.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x, y: 50 }))
      paragraph.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x, y: 50 }))
      expect(window.getSelection()?.toString()).toBe(TEXT)
      frames.shift()!(0)
      const toolbar = screen.getByTestId('quote-selection-popover')
      expect(Number.parseFloat(toolbar.style.top)).toBeGreaterThan(lastLine.bottom)
      stubRect(toolbar, { width: 118, height: 46 })
      for (const frame of frames)
        frame(0)
      expect(Number.parseFloat(toolbar.style.top)).toBeGreaterThan(lastLine.bottom)
    })

    it('quotes what the gesture selected', () => {
      const onInsert = vi.fn()
      render(() => (
        <SelectionQuotePopover destination={destination(onInsert)}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)

      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      fireEvent.click(screen.getByTestId('quote-selection-button'))

      expect(onInsert).toHaveBeenCalledWith('> brown\n\n')
    })

    it('pastes the selected text without an outer blockquote', () => {
      const insert = vi.fn()
      render(() => (
        <SelectionQuotePopover destination={destination(insert)}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      fireEvent.click(screen.getByRole('button', { name: 'Paste into Chat → Review agent' }))
      expect(insert).toHaveBeenCalledWith('brown')
    })

    it('keeps the selected text when keyboard focus enters the toolbar', () => {
      const insert = vi.fn()
      render(() => (
        <SelectionQuotePopover destination={destination(insert)}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      fireEvent.keyDown(document, { key: 'Tab' })

      const quote = screen.getByRole('button', { name: 'Quote → Review agent' })
      expect(quote).toHaveFocus()
      window.getSelection()?.removeAllRanges()
      document.dispatchEvent(new Event('selectionchange'))
      fireEvent.click(quote)
      expect(insert).toHaveBeenCalledWith('> brown\n\n')
    })

    it('gives a side chat the place of the selected text after keyboard focus collapses the selection', () => {
      const start = vi.fn((_selection: SideChatSelection) => true)
      render(() => (
        <SelectionSideChatContext.Provider value={() => ({ agentTitle: () => 'Planner', disabledReason: () => undefined, start })}>
          <SelectionQuotePopover destination={destination(vi.fn())}>
            <p data-testid="selectable">{TEXT}</p>
          </SelectionQuotePopover>
        </SelectionSideChatContext.Provider>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      fireEvent.keyDown(document, { key: 'Tab' })
      window.getSelection()?.removeAllRanges()
      document.dispatchEvent(new Event('selectionchange'))
      fireEvent.click(screen.getByTestId('side-chat-selection-button'))
      expect(start).toHaveBeenCalledOnce()
      expect(start.mock.calls[0]![0]).toMatchObject({ excerpt: 'brown', rect: { left: 10, top: 40, width: 80, height: 20 } })
    })

    it('shows and focuses the selection actions from a focused scroll container', () => {
      const insert = vi.fn()
      render(() => (
        <div data-testid="scroll-container" tabIndex={0}>
          <SelectionQuotePopover destination={destination(insert)}>
            <p data-testid="selectable">{TEXT}</p>
          </SelectionQuotePopover>
        </div>
      ))
      const scroll = screen.getByTestId('scroll-container')
      const text = screen.getByTestId('selectable').firstChild as Text
      withLayout(text)
      const frames: FrameRequestCallback[] = []
      vi.mocked(window.requestAnimationFrame).mockImplementation((callback) => {
        frames.push(callback)
        return frames.length
      })
      scroll.focus()
      const selection = window.getSelection()!
      selection.collapse(text, 0)
      fireEvent.keyDown(scroll, { key: 'ArrowRight', shiftKey: true })
      selection.extend(text, 1)
      for (const frame of frames)
        frame(0)
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()

      const quote = screen.getByTestId('quote-selection-button')
      expect(fireEvent.keyDown(scroll, { key: 'Tab' })).toBe(false)
      expect(quote).toHaveFocus()
      fireEvent.click(quote)
      expect(insert).toHaveBeenCalledWith('> t\n\n')
    })

    it.each([false, true])('leaves Tab to the scroll container when selection crosses the wrapper: %s', (crossesWrapper) => {
      render(() => (
        <div data-testid="scroll-container" tabIndex={0}>
          <SelectionQuotePopover destination={destination(vi.fn())}>
            <p data-testid="selectable">{TEXT}</p>
          </SelectionQuotePopover>
          <p data-testid="outside">outside text</p>
        </div>
      ))
      const paragraph = screen.getByTestId('selectable')
      const inside = paragraph.firstChild as Text
      const outside = screen.getByTestId('outside').firstChild as Text
      withLayout(inside)
      doubleTap(paragraph, 2)
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()

      const scroll = screen.getByTestId('scroll-container')
      scroll.focus()
      window.getSelection()!.setBaseAndExtent(crossesWrapper ? inside : outside, 0, outside, 4)
      expect(fireEvent.keyDown(scroll, { key: 'Tab' })).toBe(true)
      expect(scroll).toHaveFocus()
    })

    it('does not take Tab back after focus leaves the selection actions', () => {
      render(() => (
        <>
          <SelectionQuotePopover destination={destination(vi.fn())}>
            <p data-testid="selectable">{TEXT}</p>
          </SelectionQuotePopover>
          <button type="button">Next control</button>
        </>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      fireEvent.keyDown(document.body, { key: 'Tab' })
      expect(screen.getByTestId('quote-selection-button')).toHaveFocus()

      const next = screen.getByRole('button', { name: 'Next control' })
      next.focus()
      const offset = TEXT.indexOf('brown')
      window.getSelection()?.setBaseAndExtent(paragraph.firstChild!, offset, paragraph.firstChild!, offset + 5)
      expect(window.getSelection()?.toString()).toBe('brown')
      expect(fireEvent.keyDown(next, { key: 'Tab' })).toBe(true)
      expect(next).toHaveFocus()
    })

    it('shows the selection actions if Shift is released before ArrowRight', () => {
      render(() => (
        <SelectionQuotePopover>
          <p data-testid="selectable" tabindex="0">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      const text = paragraph.firstChild as Text
      withLayout(text)
      const frames: FrameRequestCallback[] = []
      vi.mocked(window.requestAnimationFrame).mockImplementation((callback) => {
        frames.push(callback)
        return frames.length
      })
      paragraph.focus()
      const selection = window.getSelection()!
      selection.collapse(text, 0)
      fireEvent.keyDown(paragraph, { key: 'ArrowRight', shiftKey: true })
      selection.extend(text, 1)
      fireEvent(document, new Event('selectionchange'))
      fireEvent.keyUp(paragraph, { key: 'Shift' })
      fireEvent.keyUp(paragraph, { key: 'ArrowRight' })
      for (const frame of frames)
        frame(0)
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
    })

    it('preserves the selection when the destination rejects the insertion', () => {
      render(() => (
        <SelectionQuotePopover destination={destination(() => false)}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      fireEvent.click(screen.getByTestId('quote-selection-button'))
      expect(window.getSelection()?.toString()).toBe('brown')
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
    })

    it('does not schedule a selection frame for keyboard navigation in another surface', () => {
      render(() => (
        <>
          <SelectionQuotePopover><p data-testid="selectable">{TEXT}</p></SelectionQuotePopover>
          <input aria-label="Outside input" />
        </>
      ))
      withLayout(screen.getByTestId('selectable').firstChild as Text)
      const outside = screen.getByRole('textbox', { name: 'Outside input' })
      outside.focus()
      fireEvent.keyDown(outside, { key: 'ArrowRight', shiftKey: true })
      fireEvent.keyUp(outside, { key: 'ArrowRight', shiftKey: true })
      expect(window.requestAnimationFrame).not.toHaveBeenCalled()
    })

    it('keeps copy available with no chat destination', () => {
      render(() => (
        <SelectionQuotePopover>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)
      expect(screen.getByRole('button', { name: 'Copy' })).toBeEnabled()
      expect(screen.getByRole('button', { name: 'Quote' })).toBeDisabled()
      expect(screen.getByRole('button', { name: 'Paste into Chat' })).toBeDisabled()
    })

    it('preserves the caret placed in the composer by the quote action', () => {
      const composer = document.createElement('div')
      composer.tabIndex = 0
      composer.append(document.createElement('p'))
      document.body.append(composer)
      try {
        render(() => (
          <SelectionQuotePopover destination={destination(() => {
            composer.focus()
            window.getSelection()?.collapse(composer.firstChild!, 0)
          })}
          >
            <p data-testid="selectable">{TEXT}</p>
          </SelectionQuotePopover>
        ))
        const paragraph = screen.getByTestId('selectable')
        withLayout(paragraph.firstChild as Text)
        doubleTap(paragraph, TEXT.indexOf('brown') + 2)
        fireEvent.click(screen.getByTestId('quote-selection-button'))

        expect(composer).toHaveFocus()
        expect(window.getSelection()?.anchorNode).toBe(composer.firstChild)
      }
      finally {
        composer.remove()
      }
    })

    // The popover is a CHILD of the element the gesture attaches to, so a third
    // tap that lands on it would otherwise select its own button label.
    it('keeps the gesture off its own buttons', () => {
      render(() => (
        <SelectionQuotePopover destination={destination(vi.fn())}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      doubleTap(paragraph, TEXT.indexOf('brown') + 2)

      expect(screen.getByTestId('quote-selection-popover')).toHaveAttribute('data-no-tap-select')
    })

    it('drops the gesture when it unmounts', () => {
      const rendered = render(() => (
        <SelectionQuotePopover destination={destination(vi.fn())}>
          <p data-testid="selectable">{TEXT}</p>
        </SelectionQuotePopover>
      ))
      const paragraph = screen.getByTestId('selectable')
      withLayout(paragraph.firstChild as Text)
      rendered.unmount()

      doubleTap(paragraph, TEXT.indexOf('brown') + 2)

      expect(window.getSelection()?.toString()).toBe('')
    })
  })

  it('forwards a class to the selection wrapper', () => {
    const { container } = render(() => (
      <SelectionQuotePopover
        class="non-shrinking-scroll-root"
        destination={destination(vi.fn())}
      >
        <p>content</p>
      </SelectionQuotePopover>
    ))

    expect(container.firstElementChild).toHaveClass('non-shrinking-scroll-root')
  })

  it('cancels pending selection frames on cleanup', () => {
    const callbacks = new Map<number, FrameRequestCallback>()
    let nextFrame = 1
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      const id = nextFrame++
      callbacks.set(id, cb)
      return id
    })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation((id) => {
      callbacks.delete(id)
    })
    const onSelectionActiveChange = vi.fn()
    const rendered = render(() => (
      <SelectionQuotePopover
        destination={destination(vi.fn())}
        onSelectionActiveChange={onSelectionActiveChange}
      >
        <p data-testid="selectable">selected text</p>
      </SelectionQuotePopover>
    ))
    const textNode = screen.getByTestId('selectable').firstChild!

    mockSelection({
      isCollapsed: false,
      anchorNode: textNode,
      focusNode: textNode,
      toString: () => 'selected text',
      getRangeAt: () => ({
        commonAncestorContainer: textNode,
        toString: () => 'selected text',
        getClientRects: () => [
          {
            left: 0,
            right: 10,
            top: 10,
            bottom: 20,
          },
        ],
      }) as unknown as Range,
    })

    fireEvent.mouseUp(screen.getByTestId('selectable'))
    rendered.unmount()

    for (const cb of callbacks.values())
      cb(0)

    expect(cancelFrame).toHaveBeenCalledWith(1)
    expect(onSelectionActiveChange).not.toHaveBeenCalledWith(true)

    requestFrame.mockRestore()
    cancelFrame.mockRestore()
  })

  it('clears active selection state when copying without waiting for selectionchange', async () => {
    const writeText = vi.fn()
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      cb(0)
      return 1
    })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const removeAllRanges = vi.fn()
    const onSelectionActiveChange = vi.fn()
    try {
      render(() => (
        <SelectionQuotePopover
          destination={destination(vi.fn())}
          onSelectionActiveChange={onSelectionActiveChange}
        >
          <p data-testid="selectable">selected text</p>
        </SelectionQuotePopover>
      ))
      const textNode = screen.getByTestId('selectable').firstChild!
      const selectedFragment = document.createDocumentFragment()
      selectedFragment.append(document.createTextNode('selected text'))

      mockSelection({
        isCollapsed: false,
        rangeCount: 1,
        anchorNode: textNode,
        focusNode: textNode,
        toString: () => 'selected text',
        removeAllRanges,
        getRangeAt: () => ({
          commonAncestorContainer: textNode,
          getClientRects: () => [
            {
              left: 0,
              right: 10,
              top: 10,
              bottom: 20,
            },
          ],
          cloneContents: () => selectedFragment.cloneNode(true),
        }) as unknown as Range,
      })

      fireEvent.mouseUp(screen.getByTestId('selectable'))
      fireEvent.click(screen.getByTestId('copy-selection-button'))
      // The handler awaits the write, so its three closing statements land a
      // microtask after the click rather than inside it.
      await flush()

      expect(writeText).toHaveBeenCalledWith('selected text')
      expect(removeAllRanges).toHaveBeenCalled()
      expect(onSelectionActiveChange).toHaveBeenLastCalledWith(false)
      expect(screen.queryByTestId('quote-selection-popover')).not.toBeInTheDocument()
      expect(showWarnToastWithLoggedCause).not.toHaveBeenCalled()
    }
    finally {
      if (clipboardDescriptor)
        Object.defineProperty(navigator, 'clipboard', clipboardDescriptor)
      else
        Reflect.deleteProperty(navigator, 'clipboard')
      requestFrame.mockRestore()
      cancelFrame.mockRestore()
    }
  })

  // A non-secure origin (plain http:// on a LAN, which is how the app is read on
  // a phone) exposes no `navigator.clipboard` at all, and jsdom implements no
  // `execCommand` for the fallback to reach either -- so nothing is copied.
  //
  // Clearing the highlight and closing the popover is the app SAYING "copied".
  // Doing it here reported a copy that never happened, which is the whole reason
  // an unreachable clipboard read as a dead button. The selection stays up, and
  // the Copy button with it, so the user can try again once told why.
  it('keeps the selection and the popover when the write does not land', async () => {
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      cb(0)
      return 1
    })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const removeAllRanges = vi.fn()
    const onSelectionActiveChange = vi.fn()
    try {
      render(() => (
        <SelectionQuotePopover
          destination={destination(vi.fn())}
          onSelectionActiveChange={onSelectionActiveChange}
        >
          <p data-testid="selectable">selected text</p>
        </SelectionQuotePopover>
      ))
      const textNode = screen.getByTestId('selectable').firstChild!
      const selectedFragment = document.createDocumentFragment()
      selectedFragment.append(document.createTextNode('selected text'))

      mockSelection({
        isCollapsed: false,
        rangeCount: 1,
        anchorNode: textNode,
        focusNode: textNode,
        toString: () => 'selected text',
        removeAllRanges,
        getRangeAt: () => ({
          commonAncestorContainer: textNode,
          getClientRects: () => [
            {
              left: 0,
              right: 10,
              top: 10,
              bottom: 20,
            },
          ],
          cloneContents: () => selectedFragment.cloneNode(true),
        }) as unknown as Range,
      })

      fireEvent.mouseUp(screen.getByTestId('selectable'))
      fireEvent.click(screen.getByTestId('copy-selection-button'))
      await flush()

      expect(removeAllRanges).not.toHaveBeenCalled()
      expect(onSelectionActiveChange).toHaveBeenLastCalledWith(true)
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
      // ...and the user is told why, rather than left to guess at a button that
      // appears to do nothing.
      expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)
      expect(showWarnToastWithLoggedCause.mock.calls[0]![0]).toContain('Could not copy')
    }
    finally {
      if (clipboardDescriptor)
        Object.defineProperty(navigator, 'clipboard', clipboardDescriptor)
      else
        Reflect.deleteProperty(navigator, 'clipboard')
      requestFrame.mockRestore()
      cancelFrame.mockRestore()
    }
  })

  it.each([true, false])('keeps a newer source range during a clipboard write (selectionchange: %s)', async (notify) => {
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    const { promise, resolve } = deferred<void>()
    const writeText = vi.fn(() => promise)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [
        {
          left: 0,
          right: 10,
          top: 10,
          bottom: 20,
        },
      ],
    })
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0)
      return 1
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const selection = window.getSelection()!
    onTestFinished(() => {
      selection.removeAllRanges()
      if (originalClipboard)
        Object.defineProperty(navigator, 'clipboard', originalClipboard)
      else
        Reflect.deleteProperty(navigator, 'clipboard')
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    })

    render(() => (
      <SelectionQuotePopover>
        <p data-testid="first">first text</p>
        <p data-testid="second">second text</p>
      </SelectionQuotePopover>
    ))
    const first = screen.getByTestId('first')
    const second = screen.getByTestId('second')
    selection.selectAllChildren(first)
    fireEvent.mouseUp(first)
    fireEvent.keyDown(document, { key: 'Tab' })
    const copy = screen.getByRole('button', { name: 'Copy' })
    expect(copy).toHaveFocus()
    fireEvent.click(copy)
    expect(writeText).toHaveBeenCalledWith('first text')

    selection.selectAllChildren(second)
    if (notify)
      fireEvent(document, new Event('selectionchange'))
    resolve()
    await flush()
    expect(selection.toString()).toBe('second text')
    expect(copy).toHaveFocus()
  })

  it('shows the toolbar where a mouse drag ended, not at the right end of a selected line box', () => {
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    // A drag over the gutter selects whole lines. The range then reports the full-width box of each
    // line that it selects completely, so its last rectangle ends at the right edge of the view.
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [
        {
          left: 0,
          right: 900,
          top: 100,
          bottom: 120,
        },
        {
          left: 0,
          right: 900,
          top: 140,
          bottom: 160,
        },
      ],
    })
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0)
      return 1
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const selection = window.getSelection()!
    onTestFinished(() => {
      selection.removeAllRanges()
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    })

    render(() => (
      <SelectionQuotePopover>
        <pre data-testid="lines">{'mac := hmac.New(sha256.New, secret)\nmac.Write(payload)\n'}</pre>
      </SelectionQuotePopover>
    ))
    const lines = screen.getByTestId('lines')
    fireEvent.mouseDown(lines, { clientX: 60, clientY: 105 })
    selection.selectAllChildren(lines)
    fireEvent.mouseUp(lines, { clientX: 60, clientY: 150 })

    const toolbar = screen.getByTestId('quote-selection-popover')
    expect(Number.parseFloat(toolbar.style.left)).toBe(60)
    // Above the line where the drag ended.
    expect(Number.parseFloat(toolbar.style.top)).toBeLessThan(150)
    expect(Number.parseFloat(toolbar.style.top)).toBeGreaterThan(120)
  })

  it('keeps the toolbar at the end of the selection after a click that did not drag', () => {
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [
        {
          left: 40,
          right: 180,
          top: 140,
          bottom: 160,
        },
      ],
    })
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0)
      return 1
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const selection = window.getSelection()!
    onTestFinished(() => {
      selection.removeAllRanges()
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    })

    render(() => (
      <SelectionQuotePopover>
        <p data-testid="word">selected</p>
      </SelectionQuotePopover>
    ))
    const word = screen.getByTestId('word')
    // A double click selects a word without moving the pointer more than a few pixels.
    fireEvent.mouseDown(word, { clientX: 60, clientY: 150 })
    selection.selectAllChildren(word)
    fireEvent.mouseUp(word, { clientX: 62, clientY: 151 })

    expect(Number.parseFloat(screen.getByTestId('quote-selection-popover').style.left)).toBe(180)
  })

  it('keeps the toolbar at the end of the selection for a keyboard selection', () => {
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [
        {
          left: 40,
          right: 180,
          top: 140,
          bottom: 160,
        },
      ],
    })
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0)
      return 1
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const selection = window.getSelection()!
    onTestFinished(() => {
      selection.removeAllRanges()
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    })

    render(() => (
      <SelectionQuotePopover>
        <p data-testid="text">selected words</p>
      </SelectionQuotePopover>
    ))
    const text = screen.getByTestId('text')
    selection.selectAllChildren(text)
    fireEvent.keyDown(text, { key: 'ArrowRight', shiftKey: true })

    const toolbar = screen.getByTestId('quote-selection-popover')
    expect(Number.parseFloat(toolbar.style.left)).toBe(180)
  })

  /**
   * The toolbar after it opens: a scroll, a change of the selection, and the edges of the view.
   *
   * jsdom has no layout, so each case gives every Range the rects in `rects`, and runs each animation
   * frame at once.
   */
  describe('where the toolbar goes after it opens', () => {
    let rects: { left: number, right: number, top: number, bottom: number }[]

    function layOutRanges() {
      const original = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', {
        configurable: true,
        value: () => rects,
      })
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
        callback(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const selection = window.getSelection()!
      onTestFinished(() => {
        selection.removeAllRanges()
        if (original)
          Object.defineProperty(Range.prototype, 'getClientRects', original)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      })
      return selection
    }

    function pointer(coarse: boolean) {
      vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: coarse })))
      onTestFinished(() => {
        vi.unstubAllGlobals()
      })
    }

    function toolbarAt() {
      const toolbar = screen.getByTestId('quote-selection-popover')
      return {
        top: Number.parseFloat(toolbar.style.top),
        left: Number.parseFloat(toolbar.style.left),
      }
    }

    it('follows the end of the selection when it changes, and drops the point where a drag ended', () => {
      pointer(false)
      rects = [
        {
          left: 0,
          right: 900,
          top: 100,
          bottom: 120,
        },
      ]
      const selection = layOutRanges()
      render(() => (
        <SelectionQuotePopover>
          <p data-testid="first">first paragraph</p>
          <p data-testid="second">second paragraph</p>
        </SelectionQuotePopover>
      ))
      const first = screen.getByTestId('first')
      fireEvent.mouseDown(first, { clientX: 60, clientY: 105 })
      selection.selectAllChildren(first)
      fireEvent.mouseUp(first, { clientX: 60, clientY: 115 })
      stubRect(screen.getByTestId('quote-selection-popover'), { width: 120, height: 30 })
      expect(toolbarAt().left).toBe(60)

      // A handle drag or Shift moves an end of the selection.
      rects = [
        {
          left: 0,
          right: 500,
          top: 200,
          bottom: 220,
        },
      ]
      selection.selectAllChildren(screen.getByTestId('second'))
      document.dispatchEvent(new Event('selectionchange'))
      expect(toolbarAt()).toEqual({ top: 200 - 30 - 4, left: 500 })
    })

    it('moves with the selection when an element scrolls', () => {
      pointer(false)
      rects = [
        {
          left: 0,
          right: 200,
          top: 300,
          bottom: 320,
        },
      ]
      const selection = layOutRanges()
      render(() => (
        <div data-testid="scroller">
          <SelectionQuotePopover>
            <p data-testid="text">some text</p>
          </SelectionQuotePopover>
        </div>
      ))
      const text = screen.getByTestId('text')
      selection.selectAllChildren(text)
      fireEvent.mouseUp(text)
      stubRect(screen.getByTestId('quote-selection-popover'), { width: 120, height: 30 })
      // Placed before the toolbar had a size to measure.
      expect(toolbarAt().top).toBe(300 - 4)

      // A scroll event does not bubble. The toolbar hears it in the capture phase.
      rects = [
        {
          left: 0,
          right: 200,
          top: 150,
          bottom: 170,
        },
      ]
      screen.getByTestId('scroller').dispatchEvent(new Event('scroll'))
      expect(toolbarAt().top).toBe(150 - 30 - 4)
      expect(selection.toString()).toBe('some text')
    })

    it('hides while the selection is scrolled out of view, and shows again when it returns', () => {
      pointer(false)
      rects = [
        {
          left: 0,
          right: 200,
          top: 300,
          bottom: 320,
        },
      ]
      const selection = layOutRanges()
      render(() => (
        // The longhand: happy-dom computes no `overflow-y` from the `overflow` shorthand.
        <div data-testid="scroller" style={{ 'overflow-y': 'auto' }}>
          <SelectionQuotePopover>
            <p data-testid="text">some text</p>
          </SelectionQuotePopover>
        </div>
      ))
      const scroller = screen.getByTestId('scroller')
      stubRect(scroller, {
        top: 100,
        bottom: 500,
        left: 0,
        right: 800,
      })
      const text = screen.getByTestId('text')
      selection.selectAllChildren(text)
      fireEvent.mouseUp(text)
      const toolbar = screen.getByTestId('quote-selection-popover')
      stubRect(toolbar, { width: 120, height: 30 })
      expect(toolbar.style.visibility).toBe('')

      // Above the top of the scroller, though still inside the viewport, behind what sits above it.
      rects = [
        {
          left: 0,
          right: 200,
          top: 40,
          bottom: 60,
        },
      ]
      scroller.dispatchEvent(new Event('scroll'))
      expect(toolbar.style.visibility).toBe('hidden')
      expect(screen.getByTestId('quote-selection-popover')).toBe(toolbar)
      expect(selection.toString()).toBe('some text')

      rects = [
        {
          left: 0,
          right: 200,
          top: 260,
          bottom: 280,
        },
      ]
      scroller.dispatchEvent(new Event('scroll'))
      expect(toolbar.style.visibility).toBe('')
      expect(toolbarAt().top).toBe(260 - 34)
    })

    it('dismisses the toolbar when the selection is gone, not only out of view', () => {
      pointer(false)
      rects = [
        {
          left: 0,
          right: 200,
          top: 300,
          bottom: 320,
        },
      ]
      const selection = layOutRanges()
      render(() => (
        <div data-testid="scroller">
          <SelectionQuotePopover>
            <p data-testid="text">some text</p>
          </SelectionQuotePopover>
        </div>
      ))
      const text = screen.getByTestId('text')
      selection.selectAllChildren(text)
      fireEvent.mouseUp(text)
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()

      selection.removeAllRanges()
      screen.getByTestId('scroller').dispatchEvent(new Event('scroll'))
      expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
    })

    // iOS WebKit answers a tap on a selection rect with its own callout, so a touch toolbar over the
    // selection never receives the tap.
    it('keeps a touch toolbar off the selection near the bottom of the viewport', () => {
      pointer(true)
      rects = [
        {
          left: 40,
          right: 300,
          top: innerHeight - 70,
          bottom: innerHeight - 50,
        },
        {
          left: 20,
          right: 300,
          top: innerHeight - 50,
          bottom: innerHeight - 30,
        },
        {
          left: 20,
          right: 200,
          top: innerHeight - 30,
          bottom: innerHeight - 10,
        },
      ]
      const selection = layOutRanges()
      render(() => (
        <div data-testid="scroller">
          <SelectionQuotePopover>
            <p data-testid="text">three lines of text</p>
          </SelectionQuotePopover>
        </div>
      ))
      const text = screen.getByTestId('text')
      selection.selectAllChildren(text)
      fireEvent.mouseUp(text)
      stubRect(screen.getByTestId('quote-selection-popover'), { width: 120, height: 30 })
      screen.getByTestId('scroller').dispatchEvent(new Event('scroll'))

      // Below the last line leaves the viewport, and the platform's own selection menu takes the band
      // above the first line, so the toolbar goes above that band.
      expect(toolbarAt()).toEqual({ top: innerHeight - 70 - PLATFORM_MENU_BAND_PX - 34, left: 40 })
    })
  })

  it('clamps within visualViewport above the iOS keyboard and repositions live on viewport shifts', () => {
    const vv = createMockVisualViewport(262, 452)
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 262)
    vi.stubGlobal('visualViewport', vv)
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })))
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    render(() => (
      <SelectionQuotePopover destination={destination(vi.fn())}>
        <p data-testid="selectable">selected text</p>
      </SelectionQuotePopover>
    ))
    const textNode = screen.getByTestId('selectable').firstChild!
    let selectionRect = {
      left: 20,
      right: 120,
      top: 600,
      bottom: 620,
    }
    mockSelection({
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: textNode,
      focusNode: textNode,
      toString: () => 'selected text',
      getRangeAt: () => ({
        commonAncestorContainer: textNode,
        toString: () => 'selected text',
        getClientRects: () => [
          selectionRect,
        ],
      }) as unknown as Range,
    })

    fireEvent.mouseUp(screen.getByTestId('selectable'))
    const popover = screen.getByTestId('quote-selection-popover')
    stubRect(popover, { width: 140, height: 30 })

    // Re-clamp against visible band [452, 714]: selection top 600 -> 566 stays inside [452, 714]
    // instead of clamping off-screen to innerHeight - 30 = 232.
    vv.dispatch('resize')
    expect(popover.style.top).toBe('566px')
    expect(popover.style.left).toBe('120px')

    // Viewport scrolls and selection moves near the top of the visible band (offsetTop 520):
    // top = 530 - 34 = 496 < 520 -> flips below to bottom + 4 = 554.
    vv.offsetTop = 520
    selectionRect = {
      left: 20,
      right: 320,
      top: 530,
      bottom: 550,
    }
    vv.dispatch('scroll')
    expect(popover.style.top).toBe('554px')
    // Right edge 320 + 140 = 460 > 390 -> clamps left to 250.
    expect(popover.style.left).toBe('250px')
  })

  it('positions, copies, and quotes WebKit Shadow DOM selections when isCollapsed is true', async () => {
    const writeText = vi.fn()
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      cb(0)
      return 1
    })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [
        {
          left: 20,
          right: 140,
          top: 80,
          bottom: 100,
        },
      ],
    })
    const onInsert = vi.fn()
    const removeAllRanges = vi.fn()

    try {
      const { container } = render(() => (
        <SelectionQuotePopover destination={destination(onInsert)} sourceFilePath="sample.ts">
          <div data-testid="pierre-slot" />
        </SelectionQuotePopover>
      ))
      const slot = container.querySelector('[data-testid="pierre-slot"]')!
      const { host, shadow } = mountPierreShadow(
        slot,
        '<pre data-file><code data-code>'
        + '<div data-gutter><div>10</div><div>11</div><div>12</div></div>'
        + '<div data-content>'
        + '<div data-line data-line-num="10">const first = 1</div>'
        + '<div data-line data-line-num="11">\n</div>'
        + '<div data-line data-line-num="12">const third = 3</div>'
        + '</div></code></pre>',
      )

      const content = shadow.querySelector('[data-content]')!
      const stubWebKitSelection = () => {
        vi.spyOn(window, 'getSelection').mockReturnValue(createComposedSelectionStub([], {
          anchorNode: host,
          focusNode: host,
          removeAllRanges,
          getComposedRanges: (opts?: { shadowRoots?: ShadowRoot[] }) => {
            expect(opts?.shadowRoots).toContain(shadow)
            return [
              {
                startContainer: content,
                startOffset: 0,
                endContainer: content,
                endOffset: 3,
                collapsed: false,
              } as StaticRange,
            ]
          },
        }))
      }

      // 1. Copy writes newline-preserved text without doubling empty lines or leaking gutter.
      stubWebKitSelection()
      fireEvent.mouseUp(slot)
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
      fireEvent.click(screen.getByTestId('copy-selection-button'))
      await flush()
      expect(writeText).toHaveBeenCalledWith('From @sample.ts (Line 10-12):\n\n```\nconst first = 1\n\nconst third = 3\n```')
      expect(removeAllRanges).toHaveBeenCalledTimes(1)

      // Quote adds a blockquote around the same fenced content.
      stubWebKitSelection()
      fireEvent.mouseUp(slot)
      fireEvent.click(screen.getByTestId('quote-selection-button'))
      expect(onInsert).toHaveBeenCalledWith('From @sample.ts (Line 10-12):\n\n> ```\n> const first = 1\n> \n> const third = 3\n> ```\n\n')
      expect(removeAllRanges).toHaveBeenCalledTimes(2)
    }
    finally {
      if (clipboardDescriptor)
        Object.defineProperty(navigator, 'clipboard', clipboardDescriptor)
      else
        Reflect.deleteProperty(navigator, 'clipboard')
      Reflect.deleteProperty(Range.prototype, 'getClientRects')
      requestFrame.mockRestore()
      cancelFrame.mockRestore()
    }
  })

  describe('selectedLineExcerpt', () => {
    it('stays closed when undefined, formats Quote and Copy identically to drag-selection, and leaves textSelectionActive false', async () => {
      const writeText = vi.fn(() => Promise.resolve())
      const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: { writeText },
      })
      const onInsert = vi.fn()
      const onClear = vi.fn()
      const onSelectionActiveChange = vi.fn()
      const [excerpt, setExcerpt] = createSignal<SelectedLineExcerpt | undefined>(undefined)

      try {
        render(() => (
          <SelectionQuotePopover
            sourceFilePath="sample.ts"
            destination={destination(onInsert)}
            selectedLineExcerpt={excerpt()}
            onSelectionActiveChange={onSelectionActiveChange}
          >
            <div data-testid="code-body">body</div>
          </SelectionQuotePopover>
        ))

        // Quiet navigation (`undefined`): popover stays closed.
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()

        // Manual gutter selection opens popover without triggering textSelectionActive or eagerly reading text.
        const getText = vi.fn(() => 'const a = 1\nconst b = 2\nreturn a + b')
        setExcerpt({
          lines: { startLine: 10, endLine: 12 },
          getText,
          language: 'ts',
          anchorRect: () => new DOMRect(20, 120, 300, 20),
          onClear,
        })
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
        expect(onSelectionActiveChange).not.toHaveBeenCalledWith(true)
        expect(getText).not.toHaveBeenCalled()

        // Pressing Tab while wrapper has focus moves keyboard focus into the popover in `'lines'` mode.
        const codeBody = screen.getByTestId('code-body')
        codeBody.tabIndex = 0
        codeBody.focus()
        fireEvent.keyDown(document, { key: 'Tab' })
        expect(screen.getByTestId('quote-selection-popover').contains(document.activeElement)).toBe(true)

        // Quote formats identically to drag-selection and clears selection.
        fireEvent.click(screen.getByTestId('quote-selection-button'))
        expect(getText).toHaveBeenCalledTimes(1)
        expect(onInsert).toHaveBeenCalledWith(
          'From @sample.ts (Line 10-12):\n\n> ```ts\n> const a = 1\n> const b = 2\n> return a + b\n> ```\n\n',
        )
        expect(onClear).toHaveBeenCalledTimes(1)
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()

        // Copy writes fenced code to clipboard and calls onClear.
        setExcerpt(undefined)
        setExcerpt({
          lines: { startLine: 10, endLine: 12 },
          getText: () => 'const a = 1\nconst b = 2\nreturn a + b',
          language: 'ts',
          anchorRect: () => new DOMRect(20, 120, 300, 20),
          onClear,
        })
        fireEvent.click(screen.getByTestId('copy-selection-button'))
        await flush()
        expect(writeText).toHaveBeenCalledWith(
          'From @sample.ts (Line 10-12):\n\n```ts\nconst a = 1\nconst b = 2\nreturn a + b\n```',
        )
        expect(onClear).toHaveBeenCalledTimes(2)
      }
      finally {
        if (clipboardDescriptor)
          Object.defineProperty(navigator, 'clipboard', clipboardDescriptor)
        else
          Reflect.deleteProperty(navigator, 'clipboard')
      }
    })

    it('preserves clampFrame across trailing mouseup, ignores empty selectionchange, protects in-wrapper Shadow DOM gutter clicks, and dismisses on outside/other-tile/Escape/active=false', () => {
      const rafCallbacks: FrameRequestCallback[] = []
      const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
        rafCallbacks.push(cb)
        return rafCallbacks.length
      })
      const vv = createMockVisualViewport(800)
      vv.width = 1000
      const origVisualViewport = Object.getOwnPropertyDescriptor(window, 'visualViewport')
      Object.defineProperty(window, 'visualViewport', {
        configurable: true,
        value: vv,
      })
      const onClear = vi.fn()
      const [active, setActive] = createSignal(true)
      const [excerpt, setExcerpt] = createSignal<SelectedLineExcerpt | undefined>(undefined)
      let currentRect = new DOMRect(40, 200, 300, 20)

      try {
        const view = render(() => (
          <div>
            <SelectionQuotePopover
              active={active()}
              sourceFilePath="sample.ts"
              destination={destination(vi.fn())}
              selectedLineExcerpt={excerpt()}
            >
              <div data-testid="inner-slot" />
            </SelectionQuotePopover>
            <div data-testid="other-tile">
              <div data-gutter="" data-testid="other-gutter">1</div>
            </div>
          </div>
        ))
        onTestFinished(() => view.unmount())

        const innerSlot = screen.getByTestId('inner-slot')
        const { shadow } = mountPierreShadow(
          innerSlot,
          '<pre><code data-code><div data-gutter><div data-column-number="10">10</div></div><div data-content><div data-line>a</div></div></code></pre>',
        )
        const shadowGutter = shadow.querySelector('[data-column-number="10"]') as HTMLElement
        const preserveGutter = (path: readonly EventTarget[]) =>
          path.some(node => node instanceof Element && node.closest('[data-gutter], [data-column-number]') !== null)

        setExcerpt({
          lines: { startLine: 10, endLine: 10 },
          getText: () => 'a',
          language: 'ts',
          anchorRect: () => currentRect,
          preserveOnMouseDown: preserveGutter,
          onClear,
        })
        const popover = screen.getByTestId('quote-selection-popover')
        stubRect(popover, {
          left: 0,
          top: 0,
          width: 120,
          height: 32,
        })

        // Trailing mouseup with empty selection must NOT cancel clampFrame.
        cancelFrame.mockClear()
        fireEvent.mouseUp(innerSlot)
        expect(cancelFrame).not.toHaveBeenCalled()

        // Empty selectionchange must NOT dismiss `'lines'` mode.
        mockSelection({
          isCollapsed: true,
          anchorNode: null,
          focusNode: null,
          toString: () => '',
        })
        fireEvent(document, new Event('selectionchange'))
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()

        // Visual viewport resize re-anchors using anchorRect() (flush rAF hubCoalescer).
        currentRect = new DOMRect(40, 320, 300, 20)
        vv.dispatch('resize')
        while (rafCallbacks.length > 0)
          rafCallbacks.shift()!(16)
        expect(Number.parseFloat(popover.style.top)).toBeGreaterThan(250)

        // Mousedown on Shadow DOM gutter INSIDE wrapperRef preserves popover & selection (Shift+click).
        shadowGutter.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, composed: true, shiftKey: true }))
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
        expect(onClear).not.toHaveBeenCalled()

        // Mousedown on a non-gutter code line INSIDE wrapperRef dismisses and calls onClear.
        const shadowLine = shadow.querySelector('[data-line]') as HTMLElement
        shadowLine.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, composed: true }))
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
        expect(onClear).toHaveBeenCalledTimes(1)

        // Re-open, then mousedown on a gutter OUTSIDE wrapperRef (another tile) dismisses and calls onClear.
        setExcerpt(undefined)
        setExcerpt({
          lines: { startLine: 10, endLine: 10 },
          getText: () => 'a',
          language: 'ts',
          anchorRect: () => currentRect,
          preserveOnMouseDown: preserveGutter,
          onClear,
        })
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
        fireEvent.mouseDown(screen.getByTestId('other-gutter'))
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
        expect(onClear).toHaveBeenCalledTimes(2)

        // Re-open, verify open native dialog blocks Escape from clearing `'lines'`, then Escape clears once dialog closes.
        setExcerpt(undefined)
        setExcerpt({
          lines: { startLine: 10, endLine: 10 },
          getText: () => 'a',
          language: 'ts',
          anchorRect: () => currentRect,
          preserveOnMouseDown: preserveGutter,
          onClear,
        })
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
        const modal = document.createElement('dialog')
        modal.setAttribute('open', '')
        document.body.appendChild(modal)
        try {
          fireEvent.keyDown(document, { key: 'Escape' })
          expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
          expect(onClear).toHaveBeenCalledTimes(2)
        }
        finally {
          modal.remove()
        }
        fireEvent.keyDown(document, { key: 'Escape' })
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
        expect(onClear).toHaveBeenCalledTimes(3)

        // Re-open, then active={false} hides popover and tears down document mousedown listener.
        setExcerpt(undefined)
        setExcerpt({
          lines: { startLine: 10, endLine: 10 },
          getText: () => 'a',
          language: 'ts',
          anchorRect: () => currentRect,
          preserveOnMouseDown: preserveGutter,
          onClear,
        })
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
        setActive(false)
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
        fireEvent.mouseDown(document.body)
        expect(onClear).toHaveBeenCalledTimes(3)

        setActive(true)
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
        setExcerpt(undefined)
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
      }
      finally {
        if (origVisualViewport)
          Object.defineProperty(window, 'visualViewport', origVisualViewport)
        else
          Reflect.deleteProperty(window, 'visualViewport')
        requestFrame.mockRestore()
        cancelFrame.mockRestore()
      }
    })
  })

  describe('the Ask in Side Chat action', () => {
    const excerpt = (init: Partial<SelectedLineExcerpt> = {}): SelectedLineExcerpt => ({
      lines: { startLine: 3, endLine: 4 },
      getText: () => 'a\nb',
      language: 'ts',
      anchorRect: () => new DOMRect(40, 200, 300, 20),
      onClear: vi.fn(),
      ...init,
    })

    function renderWithSideChat(
      sideChat: Partial<SelectionSideChat> | undefined,
      lines: SelectedLineExcerpt,
      comment: SelectionComment = { disabledReason: () => undefined, start: vi.fn(() => true) },
    ) {
      const start = vi.fn((_selection: SideChatSelection) => true)
      const value = sideChat && { agentTitle: () => 'Planner', disabledReason: () => undefined, start, ...sideChat }
      render(() => (
        <SelectionCommentContext.Provider value={() => comment}>
          <SelectionSideChatContext.Provider value={() => value}>
            <SelectionQuotePopover
              selectedLineExcerpt={lines}
              resolveCommentTarget={createFileDiffCommentTargetResolver(() => ({ filePath: 'sample.ts', workingDir: '/repo', diffBase: 'head-vs-working' }))}
            >
              <p>text</p>
            </SelectionQuotePopover>
          </SelectionSideChatContext.Provider>
        </SelectionCommentContext.Provider>
      ))
      return { start, button: screen.queryByTestId('side-chat-selection-button') }
    }

    it('starts with the anchor that Comment uses, and then clears the selection', () => {
      const lines = excerpt({ isDiff: true, newLines: { startLine: 3, endLine: 4 } })
      const { start, button } = renderWithSideChat({}, lines)
      expect(button).toHaveAccessibleName('Ask in Side Chat…')
      vi.useFakeTimers()
      try {
        expect(hoverForTooltip(button!)).toHaveTextContent('Ask in Side Chat → Planner')
      }
      finally {
        vi.useRealTimers()
      }
      fireEvent.click(button!)
      expect(start).toHaveBeenCalledOnce()
      expect(start.mock.calls[0]![0]).toMatchObject({
        anchor: { target: { case: 'fileDiff', value: { filePath: 'sample.ts', newStartLine: 3, newEndLine: 4 } } },
        excerpt: 'a\nb',
        rect: { left: 40, top: 200, width: 300, height: 20 },
      })
      expect(lines.onClear).toHaveBeenCalledOnce()
    })

    it('starts without an anchor and without a toast for lines that no anchor describes', () => {
      showWarnToast.mockReset()
      const lines = excerpt({ isDiff: true, patch: true, lines: undefined, oldLines: { startLine: 1, endLine: 2 } })
      const { start, button } = renderWithSideChat({}, lines)
      fireEvent.click(screen.getByTestId('comment-selection-button'))
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Select lines to comment on them.')
      expect(lines.onClear).not.toHaveBeenCalled()
      fireEvent.click(button!)
      expect(showWarnToast).toHaveBeenCalledOnce()
      expect(start.mock.calls[0]![0]).toMatchObject({ anchor: undefined, excerpt: 'a\nb' })
    })

    it('starts without an anchor and without a toast for a text selection over two diff hunks', () => {
      showWarnToast.mockReset()
      const startComment = vi.fn(() => true)
      const start = vi.fn((_selection: SideChatSelection) => true)
      render(() => (
        <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start: startComment })}>
          <SelectionSideChatContext.Provider value={() => ({ agentTitle: () => 'Planner', disabledReason: () => undefined, start })}>
            <SelectionQuotePopover
              resolveCommentTarget={createFileDiffCommentTargetResolver(() => ({ filePath: 'file.ts', workingDir: '/repo', diffBase: 'head-vs-working' }))}
            >
              <pre data-diff data-file-path="file.ts">
                <code>
                  {/* The index counts the lines between the hunks, as in both diff views. */}
                  <div data-line="10" data-line-index="9,9" data-line-type="change-addition">first()</div>
                  <div data-separator>99 unmodified lines</div>
                  <div data-line="109" data-line-index="109,109" data-line-type="change-deletion">second()</div>
                </code>
              </pre>
            </SelectionQuotePopover>
          </SelectionSideChatContext.Provider>
        </SelectionCommentContext.Provider>
      ))
      const range = document.createRange()
      range.setStart(screen.getByText('first()').firstChild!, 0)
      range.setEnd(screen.getByText('second()').firstChild!, 'second()'.length)
      range.getClientRects = () => [new DOMRect(40, 200, 80, 20), new DOMRect(40, 240, 90, 20)] as unknown as DOMRectList
      const removeAllRanges = vi.fn()
      mockSelection({
        isCollapsed: false,
        anchorNode: range.startContainer,
        focusNode: range.endContainer,
        toString: () => range.toString(),
        getRangeAt: () => range,
        removeAllRanges,
      })
      fireEvent.mouseUp(screen.getByText('second()'))

      fireEvent.click(screen.getByTestId('comment-selection-button'))
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Select lines within a single diff hunk to comment.')
      expect(startComment).not.toHaveBeenCalled()
      expect(removeAllRanges).not.toHaveBeenCalled()

      fireEvent.click(screen.getByTestId('side-chat-selection-button'))
      expect(showWarnToast).toHaveBeenCalledOnce()
      expect(start).toHaveBeenCalledOnce()
      expect(start.mock.calls[0]![0]).toMatchObject({
        anchor: undefined,
        excerpt: '+first()\n\n-second()',
        rect: { left: 40, top: 200, width: 90, height: 60 },
      })
      expect(removeAllRanges).toHaveBeenCalledOnce()
    })

    it('keeps the selection when nothing started', () => {
      const lines = excerpt()
      const { button } = renderWithSideChat({ start: () => false }, lines)
      fireEvent.click(button!)
      expect(lines.onClear).not.toHaveBeenCalled()
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
    })

    it.each([
      'No agent on this Worker can answer side chats.',
      'Unarchive this workspace to ask.',
    ])('is disabled with its reason: %s', (reason) => {
      const { start, button } = renderWithSideChat({ disabledReason: () => reason }, excerpt())
      expect(button).toBeDisabled()
      expect(button).toHaveAccessibleDescription(reason)
      fireEvent.click(button!)
      expect(start).not.toHaveBeenCalled()
    })

    it('is absent where the app has no side chats', () => {
      expect(renderWithSideChat(undefined, excerpt()).button).toBeNull()
    })
  })

  describe('the Comment action', () => {
    const excerpt = (init: Partial<SelectedLineExcerpt> = {}): SelectedLineExcerpt => ({
      lines: { startLine: 3, endLine: 4 },
      getText: () => 'a\nb',
      language: 'ts',
      anchorRect: () => new DOMRect(40, 200, 300, 20),
      onClear: vi.fn(),
      ...init,
    })

    function renderWithComment(
      comment: SelectionComment | undefined,
      selectedLineExcerpt: SelectedLineExcerpt,
      resolveCommentTarget: (input: SelectionCommentInput) => SelectionCommentResult = createFileDiffCommentTargetResolver(() => ({
        filePath: 'sample.ts',
        workingDir: '/repo',
        diffBase: 'merge-base-vs-working',
      })),
    ) {
      render(() => (
        <SelectionCommentContext.Provider value={() => comment}>
          <SelectionQuotePopover
            destination={destination(vi.fn())}
            selectedLineExcerpt={selectedLineExcerpt}
            resolveCommentTarget={resolveCommentTarget}
          >
            <p>text</p>
          </SelectionQuotePopover>
        </SelectionCommentContext.Provider>
      ))
      return screen.queryByTestId('comment-selection-button')
    }

    it('starts a comment on the selected lines of a version, and then clears the selection', () => {
      const start = vi.fn(() => true)
      const lines = excerpt({ isDiff: true, beforeChange: true, oldLines: { startLine: 3, endLine: 4 } })
      fireEvent.click(renderWithComment({ disabledReason: () => undefined, start }, lines)!)
      expect(start).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        anchor: expect.objectContaining({
          target: {
            case: 'fileDiff',
            value: expect.objectContaining({
              filePath: 'sample.ts',
              workingDir: '/repo',
              diffBase: 'merge-base-vs-working',
              side: ReviewCommentSide.OLD,
              oldStartLine: 3,
              oldEndLine: 4,
              newStartLine: 0,
              newEndLine: 0,
            }),
          },
        }),
        quotedHunk: 'a\nb',
      }))
      expect(lines.onClear).toHaveBeenCalledOnce()
      expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
    })

    it('starts a BOTH file_diff comment on a mixed diff gutter selection', () => {
      const start = vi.fn(() => true)
      const lines = excerpt({
        lines: undefined,
        isDiff: true,
        patch: true,
        oldLines: { startLine: 2, endLine: 3 },
        newLines: { startLine: 2, endLine: 4 },
        getText: () => '-old\n+new',
      })
      fireEvent.click(renderWithComment({ disabledReason: () => undefined, start }, lines)!)
      expect(start).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        anchor: expect.objectContaining({
          target: {
            case: 'fileDiff',
            value: expect.objectContaining({
              side: ReviewCommentSide.BOTH,
              oldStartLine: 2,
              oldEndLine: 3,
              newStartLine: 2,
              newEndLine: 4,
            }),
          },
        }),
        quotedHunk: '-old\n+new',
      }))
      expect(lines.onClear).toHaveBeenCalledOnce()
    })

    it('keeps the selection when the comment handler refuses', () => {
      const start = vi.fn(() => false)
      const lines = excerpt({ lines: { startLine: 3, endLine: 4 } })
      const resolveLines = createFileLinesCommentTargetResolver(() => ({
        filePath: 'sample.ts',
        workingDir: '/repo',
        diffBase: 'working',
      }))
      fireEvent.click(renderWithComment({ disabledReason: () => undefined, start }, lines, resolveLines)!)
      expect(start).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        anchor: expect.objectContaining({
          target: {
            case: 'fileLines',
            value: expect.objectContaining({
              filePath: 'sample.ts',
              workingDir: '/repo',
              diffBase: 'working',
              startLine: 3,
              endLine: 4,
            }),
          },
        }),
        quotedHunk: 'a\nb',
      }))
      expect(lines.onClear).not.toHaveBeenCalled()
      expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()
    })

    it('builds file_lines for source code and file_quote with markdown source lines for prose', () => {
      const start = vi.fn(() => true)
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      const meta = () => ({ filePath: 'sample.md', workingDir: '/repo', diffBase: 'working' })
      const resolveLines = createFileLinesCommentTargetResolver(meta)
      const resolveQuote = createFileQuoteCommentTargetResolver(meta)
      try {
        const sourceRender = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover sourceFilePath="sample.md" resolveCommentTarget={resolveLines}>
              <pre>
                <span data-line-num="7">one</span>
                <span data-line-num="8">two</span>
              </pre>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const select = (element: Element, startOffset?: number, endOffset?: number) => {
          const range = document.createRange()
          if (startOffset !== undefined && endOffset !== undefined && element.firstChild) {
            range.setStart(element.firstChild, startOffset)
            range.setEnd(element.firstChild, endOffset)
          }
          else {
            range.selectNodeContents(element)
          }
          mockSelection({
            isCollapsed: false,
            rangeCount: 1,
            getRangeAt: () => range,
            toString: () => range.toString(),
            removeAllRanges: vi.fn(),
          })
          fireEvent.mouseUp(element)
        }
        select(sourceRender.container.querySelector('pre')!)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenLastCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'fileLines',
              value: expect.objectContaining({ startLine: 7, endLine: 8 }),
            },
          }),
          quotedHunk: 'onetwo',
        }))
        sourceRender.unmount()

        const proseRender = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover sourceFilePath="sample.md" resolveCommentTarget={resolveQuote}>
              <p data-md-line-start="12" data-md-line-end="13">prefix text target phrase suffix text</p>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const para = proseRender.container.querySelector('p')!
        select(para, 12, 25)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenLastCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'fileQuote',
              value: expect.objectContaining({
                quoteExact: 'target phrase',
                quotePrefix: 'prefix text ',
                quoteSuffix: ' suffix text',
                startLine: 12,
                endLine: 13,
              }),
            },
          }),
          quotedHunk: 'target phrase',
        }))
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })

    it('builds chat_message for committed chat rows, refuses pending rows, and prioritizes artifact over chat row', () => {
      const start = vi.fn(() => true)
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      const resolveChat = createChatCommentTargetResolver({
        agentId: () => 'agent-1',
        agentTitle: () => 'Planner',
      })
      try {
        const resolveQuoteContext = (ranges: readonly Range[]) => {
          const el = ranges[0]?.startContainer instanceof Element
            ? ranges[0].startContainer
            : ranges[0]?.startContainer.parentElement
          const scope = el?.closest('[data-artifact-id]') ?? undefined
          if (!scope)
            return undefined
          return {
            title: 'Plan',
            revision: '2',
            artifactId: scope.getAttribute('data-artifact-id') ?? undefined,
            revisionId: 'rev-2',
            scope,
            isCurrent: () => true,
          }
        }
        const { container } = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover
              resolveQuoteContext={resolveQuoteContext}
              resolveCommentTarget={resolveChat}
            >
              <div data-chat-row-id="row-1" data-seq="4" data-message-id="msg-4">
                <p data-testid="committed-chat">Hello world response</p>
                <div data-artifact-id="art-9">
                  <span data-testid="inline-artifact">Artifact paragraph</span>
                </div>
              </div>
              <div data-chat-row-id="pending-1">
                <p data-testid="pending-chat">Still sending</p>
              </div>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const selectEl = (el: Element) => {
          const range = document.createRange()
          range.selectNodeContents(el)
          mockSelection({
            isCollapsed: false,
            rangeCount: 1,
            getRangeAt: () => range,
            toString: () => range.toString(),
            removeAllRanges: vi.fn(),
          })
          fireEvent.mouseUp(el)
        }

        // Committed chat row -> chatMessage
        selectEl(container.querySelector('[data-testid="committed-chat"]')!)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenLastCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'chatMessage',
              value: expect.objectContaining({
                agentId: 'agent-1',
                agentTitle: 'Planner',
                messageSeq: 4n,
                messageId: 'msg-4',
                quoteExact: 'Hello world response',
              }),
            },
          }),
        }))

        // Artifact inside chat row -> artifact takes precedence
        selectEl(container.querySelector('[data-testid="inline-artifact"]')!)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenLastCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'artifact',
              value: expect.objectContaining({
                artifactId: 'art-9',
                artifactRevisionId: 'rev-2',
                artifactOrdinal: 2n,
                artifactTitle: 'Plan',
                quoteExact: 'Artifact paragraph',
              }),
            },
          }),
        }))

        // Pending chat row -> start is not called and popover stays intact
        start.mockClear()
        selectEl(container.querySelector('[data-testid="pending-chat"]')!)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).not.toHaveBeenCalled()
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })

    it('extracts file_quote with prefix and suffix from an open ShadowRoot HTML preview', () => {
      const start = vi.fn(() => true)
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      const removeAllRanges = vi.fn()
      const resolveQuote = createFileQuoteCommentTargetResolver(() => ({
        filePath: 'preview.html',
        workingDir: '/repo',
        diffBase: 'working',
      }))
      try {
        const { container } = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover sourceFilePath="preview.html" resolveCommentTarget={resolveQuote}>
              <div data-testid="html-preview-host" />
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const host = container.querySelector('[data-testid="html-preview-host"]') as HTMLElement
        const shadow = host.attachShadow({ mode: 'open' })
        shadow.innerHTML = '<article><p>Leading context before target snippet and trailing context after.</p><span data-selection-skip="">Pin</span></article>'
        const textNode = shadow.querySelector('p')!.firstChild as Text
        const exact = 'target snippet'
        const startOffset = textNode.data.indexOf(exact)
        const endOffset = startOffset + exact.length

        vi.spyOn(window, 'getSelection').mockReturnValue(createComposedSelectionStub([], {
          anchorNode: host,
          focusNode: host,
          removeAllRanges,
          getComposedRanges: (opts?: { shadowRoots?: ShadowRoot[] }) => {
            expect(opts?.shadowRoots).toContain(shadow)
            return [
              {
                startContainer: textNode,
                startOffset,
                endContainer: textNode,
                endOffset,
                collapsed: false,
              } as StaticRange,
            ]
          },
        }))

        fireEvent.mouseUp(host)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'fileQuote',
              value: expect.objectContaining({
                filePath: 'preview.html',
                workingDir: '/repo',
                quoteExact: 'target snippet',
                quotePrefix: 'Leading context before ',
                quoteSuffix: ' and trailing context after.',
                startLine: 0,
                endLine: 0,
              }),
            },
          }),
          quotedHunk: 'target snippet',
        }))
        expect(removeAllRanges).toHaveBeenCalledOnce()
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })

    it('anchors a multi-message chat selection to the starting committed row without throwing', () => {
      const start = vi.fn(() => true)
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      const resolveChat = createChatCommentTargetResolver({
        agentId: () => 'agent-1',
        agentTitle: () => 'Planner',
      })
      try {
        const { container } = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover resolveCommentTarget={resolveChat}>
              <div data-chat-row-id="row-1" data-seq="4" data-message-id="msg-4">
                <p data-testid="chat-msg-1">First message prefix start text</p>
              </div>
              <div data-chat-row-id="row-2" data-seq="5" data-message-id="msg-5">
                <p data-testid="chat-msg-2">second message end tail</p>
              </div>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const firstText = container.querySelector('[data-testid="chat-msg-1"]')!.firstChild as Text
        const secondText = container.querySelector('[data-testid="chat-msg-2"]')!.firstChild as Text
        const range = document.createRange()
        range.setStart(firstText, 'First message prefix '.length)
        range.setEnd(secondText, 'second message end'.length)

        mockSelection({
          isCollapsed: false,
          rangeCount: 1,
          anchorNode: firstText,
          focusNode: secondText,
          getRangeAt: () => range,
          toString: () => range.toString(),
          removeAllRanges: vi.fn(),
        })

        fireEvent.mouseUp(container.querySelector('[data-testid="chat-msg-2"]')!)
        expect(() => fireEvent.click(screen.getByTestId('comment-selection-button'))).not.toThrow()
        expect(start).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'chatMessage',
              value: expect.objectContaining({
                agentId: 'agent-1',
                agentTitle: 'Planner',
                messageSeq: 4n,
                messageId: 'msg-4',
                quoteExact: range.toString().trim(),
                quotePrefix: 'First message prefix ',
                quoteSuffix: '',
              }),
            },
          }),
          quotedHunk: range.toString().trim(),
        }))
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })

    it('builds artifact comments with real resolveArtifactQuoteContext for both text and element selections', () => {
      const start = vi.fn(() => true)
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      try {
        const { container } = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover
              resolveQuoteContext={resolveArtifactQuoteContext}
              resolveCommentTarget={resolveArtifactCommentTarget}
            >
              <section
                data-artifact-id="art-42"
                data-artifact-revision="rev-7"
                data-artifact-title="Architecture Plan"
                data-artifact-ordinal="3"
              >
                <div data-artifact-element="section 2" data-artifact-element-id="sec-2">
                  <p data-testid="artifact-prose">Before selected claim after.</p>
                </div>
                <div
                  data-testid="artifact-row"
                  data-artifact-element="row 5"
                  data-artifact-element-id="row-id-5"
                  data-selection-skip=""
                >
                  <button type="button" data-testid="artifact-row-trigger">Row 5</button>
                </div>
              </section>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))

        // 1. Text selection inside an artifact element with data-artifact-id and data-artifact-element-id.
        const prose = container.querySelector('[data-testid="artifact-prose"]')!
        const proseText = prose.firstChild as Text
        const range = document.createRange()
        range.setStart(proseText, 'Before '.length)
        range.setEnd(proseText, 'Before selected claim'.length)
        mockSelection({
          isCollapsed: false,
          rangeCount: 1,
          anchorNode: proseText,
          focusNode: proseText,
          getRangeAt: () => range,
          toString: () => range.toString(),
          removeAllRanges: vi.fn(),
        })
        fireEvent.mouseUp(prose)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenLastCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'artifact',
              value: expect.objectContaining({
                artifactId: 'art-42',
                artifactRevisionId: 'rev-7',
                artifactOrdinal: 3n,
                artifactTitle: 'Architecture Plan',
                elementId: 'sec-2',
                elementLabel: 'section 2',
                quoteExact: 'selected claim',
                quotePrefix: 'Before ',
                quoteSuffix: ' after.',
              }),
            },
          }),
          quotedHunk: 'selected claim',
        }))

        // 2. Element selection via onElementSelection / selectElement.
        const rowSource = container.querySelector('[data-testid="artifact-row"]') as HTMLElement
        const rowTrigger = container.querySelector('[data-testid="artifact-row-trigger"]') as HTMLElement
        stubRect(rowSource, { left: 20, top: 80, width: 200, height: 30 })
        selectElement(rowTrigger, rowSource, 'Row 5 summary')
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenLastCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'artifact',
              value: expect.objectContaining({
                artifactId: 'art-42',
                artifactRevisionId: 'rev-7',
                artifactOrdinal: 3n,
                artifactTitle: 'Architecture Plan',
                elementId: 'row-id-5',
                elementLabel: 'row 5',
                quoteExact: 'Row 5 summary',
                quotePrefix: '',
                quoteSuffix: '',
              }),
            },
          }),
          quotedHunk: 'Row 5 summary',
        }))
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })

    it('dismisses stale popover on mousedown inside data-inline-comment-overlay and suppresses mouseup/Shift+Arrow triggers inside it', () => {
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      try {
        const { container } = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start: vi.fn(() => true) })}>
            <SelectionQuotePopover sourceFilePath="sample.ts">
              <p data-testid="outer-code">outer text</p>
              <div data-inline-comment-overlay="" data-selection-skip="" data-no-tap-select="">
                <p data-testid="overlay-text">inside inline comment card</p>
                <button type="button" data-testid="overlay-edit-btn">Edit</button>
              </div>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const selectEl = (el: Element) => {
          const range = document.createRange()
          range.selectNodeContents(el)
          mockSelection({
            isCollapsed: false,
            rangeCount: 1,
            getRangeAt: () => range,
            toString: () => range.toString(),
            removeAllRanges: vi.fn(),
          })
        }

        // Open toolbar on outer code.
        const outer = container.querySelector('[data-testid="outer-code"]')!
        selectEl(outer)
        fireEvent.mouseUp(outer)
        expect(screen.getByTestId('quote-selection-popover')).toBeInTheDocument()

        // Mousedown on a button inside data-inline-comment-overlay dismisses the stale toolbar.
        const overlayBtn = container.querySelector('[data-testid="overlay-edit-btn"]')!
        fireEvent.mouseDown(overlayBtn)
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()

        // Selecting text inside data-inline-comment-overlay does NOT open the parent toolbar on mouseup or Shift+ArrowRight.
        const overlayText = container.querySelector('[data-testid="overlay-text"]')!
        selectEl(overlayText)
        fireEvent.mouseUp(overlayText)
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
        fireEvent.keyDown(overlayText, { key: 'ArrowRight', shiftKey: true })
        expect(screen.queryByTestId('quote-selection-popover')).toBeNull()
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })

    it('states why nobody can comment, and is absent without a review', () => {
      const start = vi.fn(() => true)
      const button = renderWithComment({ disabledReason: () => 'Unarchive this workspace to add comments.', start }, excerpt())!
      expect(button).toBeDisabled()
      expect(button).toHaveAccessibleName('Comment')
      expect(button).toHaveAccessibleDescription('Unarchive this workspace to add comments.')
      cleanup()
      expect(renderWithComment(undefined, excerpt())).toBeNull()
      expect(screen.getByTestId('quote-selection-button')).toBeInTheDocument()
    })

    it('warns when commenting on a pending chat row without messageSeq and scopes artifact quote context to data-artifact-revision', () => {
      const start = vi.fn(() => true)
      const startSideChat = vi.fn((_selection: SideChatSelection) => true)
      showWarnToast.mockReset()
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((frame) => {
        frame(0)
        return 1
      })
      vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', { configurable: true, value: () => [new DOMRect(20, 80, 120, 20)] })
      try {
        // Pending chat message without data-seq shows a warning toast instead of failing silently.
        const resolveChat = createChatCommentTargetResolver({
          agentId: () => 'agent-1',
          agentTitle: () => 'Planner',
        })
        const chatRender = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionSideChatContext.Provider value={() => ({ agentTitle: () => 'Planner', disabledReason: () => undefined, start: startSideChat })}>
              <SelectionQuotePopover resolveCommentTarget={resolveChat}>
                <div data-chat-row-id="row-pending" data-testid="pending-chat-row">
                  <p data-testid="pending-chat-text">Streaming reply chunk</p>
                </div>
              </SelectionQuotePopover>
            </SelectionSideChatContext.Provider>
          </SelectionCommentContext.Provider>
        ))
        const pendingText = chatRender.container.querySelector('[data-testid="pending-chat-text"]')!.firstChild as Text
        const pendingRange = document.createRange()
        pendingRange.setStart(pendingText, 0)
        pendingRange.setEnd(pendingText, 'Streaming'.length)
        mockSelection({
          isCollapsed: false,
          rangeCount: 1,
          anchorNode: pendingText,
          focusNode: pendingText,
          getRangeAt: () => pendingRange,
          toString: () => pendingRange.toString(),
          removeAllRanges: vi.fn(),
        })
        fireEvent.mouseUp(chatRender.container.querySelector('[data-testid="pending-chat-text"]')!)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).not.toHaveBeenCalled()
        expect(showWarnToast).toHaveBeenCalledWith('Wait for this message to finish before commenting on it.')
        // A question needs no anchor, so it can start on a running message.
        fireEvent.click(screen.getByTestId('side-chat-selection-button'))
        expect(showWarnToast).toHaveBeenCalledOnce()
        expect(startSideChat.mock.calls[0]![0]).toMatchObject({ anchor: undefined, excerpt: 'Streaming' })
        chatRender.unmount()

        // Artifact quote prefix/suffix extraction stays inside ShadowRoot-traversed [data-artifact-revision] scope and excludes outer chat chrome.
        const artifactRender = render(() => (
          <SelectionCommentContext.Provider value={() => ({ disabledReason: () => undefined, start })}>
            <SelectionQuotePopover
              resolveQuoteContext={resolveArtifactQuoteContext}
              resolveCommentTarget={resolveChat}
            >
              <div data-testid="outer-chrome">OUTER_CHROME_NOISE</div>
              <section
                data-artifact-id="art-9"
                data-artifact-revision="rev-2"
                data-artifact-title="Scoped Doc"
                data-artifact-ordinal="1"
              >
                <div data-testid="shadow-artifact-host" />
              </section>
            </SelectionQuotePopover>
          </SelectionCommentContext.Provider>
        ))
        const shadowHost = artifactRender.container.querySelector('[data-testid="shadow-artifact-host"]') as HTMLElement
        const shadow = shadowHost.attachShadow({ mode: 'open' })
        shadow.innerHTML = '<p>target phrase inside</p>'
        const bodyText = shadow.querySelector('p')!.firstChild as Text
        vi.spyOn(window, 'getSelection').mockReturnValue(createComposedSelectionStub([
          {
            startContainer: bodyText,
            startOffset: 0,
            endContainer: bodyText,
            endOffset: 'target phrase'.length,
            collapsed: false,
          } as StaticRange,
        ], {
          anchorNode: shadowHost,
          focusNode: shadowHost,
          removeAllRanges: vi.fn(),
        }))
        fireEvent.mouseUp(shadowHost)
        fireEvent.click(screen.getByTestId('comment-selection-button'))
        expect(start).toHaveBeenCalledWith(expect.objectContaining({
          anchor: expect.objectContaining({
            target: {
              case: 'artifact',
              value: expect.objectContaining({
                artifactId: 'art-9',
                artifactRevisionId: 'rev-2',
                quoteExact: 'target phrase',
                quotePrefix: '',
                quoteSuffix: ' inside',
              }),
            },
          }),
        }))
      }
      finally {
        if (originalRects)
          Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
        else
          Reflect.deleteProperty(Range.prototype, 'getClientRects')
      }
    })
  })
})
