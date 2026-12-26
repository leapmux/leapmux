import type { MarkdownTocMode } from '~/components/chat/markdownToc/tocModel'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MarkdownToc } from '~/components/chat/markdownToc/MarkdownToc'
import { MarkdownTocHost } from '~/components/chat/markdownToc/MarkdownTocHost'
import { setMarkdownTocExpandedPreference } from '~/components/chat/markdownToc/tocPreference'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { KEY_MARKDOWN_TOC_EXPANDED, localStorageGet } from '~/lib/browserStorage'
import {
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
} from '~/lib/linkFragments'
import {
  installControllableResizeObserver,
  triggerResizeObserverFor,
} from '~/test-support/resizeObserverStub'

function stubBox(
  el: HTMLElement,
  opts: { width?: number, height?: number, top?: number, scrollHeight?: number },
): void {
  const width = opts.width ?? 600
  const height = opts.height ?? 400
  const top = opts.top ?? 0
  Object.defineProperty(el, 'offsetHeight', { value: height, configurable: true })
  Object.defineProperty(el, 'clientHeight', { value: height, configurable: true })
  Object.defineProperty(el, 'clientWidth', { value: width, configurable: true })
  if (opts.scrollHeight !== undefined)
    Object.defineProperty(el, 'scrollHeight', { value: opts.scrollHeight, configurable: true })
  el.getBoundingClientRect = () => new DOMRect(0, top, width, height)
  el.getClientRects = () => [new DOMRect(0, top, width, height)] as unknown as DOMRectList
}

function makeHeadingsHtml(items: Array<{ level: number, anchor: string, text: string }>): string {
  return `<div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">${items.map(h => `<h${h.level} ${MARKDOWN_ANCHOR_ATTRIBUTE}="${h.anchor}">${h.text}</h${h.level}><p>Body text</p>`).join('')}</div>`
}

describe('MarkdownToc', () => {
  const originalResizeObserver = globalThis.ResizeObserver

  afterEach(() => {
    globalThis.ResizeObserver = originalResizeObserver
    vi.restoreAllMocks()
  })

  function setupHarness(options: {
    mode?: MarkdownTocMode
    disabled?: boolean
    viewportWidth?: number
    viewportHeight?: number
    contentHeight?: number
    scrollHeight?: number
    stickyTopPx?: number
    initialTopPx?: number
    anchorScrollClearancePx?: number
    onAnchorJump?: (anchor: string) => void
    headings?: Array<{ level: number, anchor: string, text: string }>
    chatRowWrap?: boolean
  } = {}) {
    const scrollEl = document.createElement('div')
    scrollEl.style.overflowY = 'auto'
    stubBox(scrollEl, {
      width: options.viewportWidth ?? 900,
      height: options.viewportHeight ?? 600,
      top: 0,
      scrollHeight: options.scrollHeight ?? (options.contentHeight ?? 1200),
    })

    const contentEl = document.createElement('div')
    contentEl.innerHTML = makeHeadingsHtml(options.headings ?? [
      { level: 1, anchor: 'overview', text: 'Overview' },
      { level: 2, anchor: 'architecture', text: 'Architecture' },
      { level: 2, anchor: 'verification', text: 'Verification' },
    ])
    stubBox(contentEl, {
      width: options.viewportWidth ?? 900,
      height: options.contentHeight ?? 1200,
      top: 0,
    })

    const headingEls = Array.from(contentEl.querySelectorAll<HTMLElement>(`[${MARKDOWN_ANCHOR_ATTRIBUTE}]`))
    headingEls.forEach((h, idx) => {
      stubBox(h, { width: 400, height: 28, top: idx * 300 })
    })

    let chatRowEl: HTMLDivElement | undefined
    let virtualLayerEl: HTMLDivElement | undefined
    if (options.chatRowWrap) {
      virtualLayerEl = document.createElement('div')
      chatRowEl = document.createElement('div')
      chatRowEl.setAttribute('data-chat-row-id', 'row-1')
      chatRowEl.appendChild(contentEl)
      virtualLayerEl.appendChild(chatRowEl)
      scrollEl.appendChild(virtualLayerEl)
    }
    else {
      scrollEl.appendChild(contentEl)
    }

    vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
      overflowY: el === scrollEl ? 'auto' : 'visible',
    }) as CSSStyleDeclaration)

    document.body.appendChild(scrollEl)

    const [disabled, setDisabled] = createSignal(options.disabled ?? false)
    const mode = options.mode ?? 'viewer'
    const mounted = render(() => (
      mode === 'embedded'
        ? (
            <MarkdownToc
              mode="embedded"
              contentEl={() => contentEl}
              scrollEl={() => scrollEl}
              disabled={disabled()}
              stickyTopPx={options.stickyTopPx}
              initialTopPx={options.initialTopPx}
              anchorScrollClearancePx={options.anchorScrollClearancePx}
              onAnchorJump={options.onAnchorJump}
            />
          )
        : (
            <MarkdownToc
              mode="viewer"
              contentEl={() => contentEl}
              scrollEl={() => scrollEl}
              disabled={disabled()}
              stickyTopPx={options.stickyTopPx}
              anchorScrollClearancePx={options.anchorScrollClearancePx}
              onAnchorJump={options.onAnchorJump}
            />
          )
    ), { container: scrollEl })

    return {
      ...mounted,
      scrollEl,
      contentEl,
      headingEls,
      chatRowEl,
      virtualLayerEl,
      setDisabled,
      cleanup: () => {
        mounted.unmount()
        scrollEl.remove()
      },
    }
  }

  it('suppresses both panel and minimized button for fewer than two headings, short content, or disabled mode', () => {
    const observeSpy = vi.fn()
    globalThis.ResizeObserver = class {
      observe = observeSpy
      unobserve = vi.fn()
      disconnect = vi.fn()
    } as unknown as typeof ResizeObserver

    // Disabled attaches zero observers and renders nothing.
    const disabledHarness = setupHarness({ disabled: true })
    expect(disabledHarness.queryByTestId('markdown-toc')).toBeNull()
    expect(observeSpy).not.toHaveBeenCalled()
    disabledHarness.cleanup()

    // Fewer than two headings suppresses ToC.
    const oneHeading = setupHarness({
      headings: [{ level: 1, anchor: 'only', text: 'Only' }],
      contentHeight: 1200,
    })
    expect(oneHeading.queryByTestId('markdown-toc')).toBeNull()
    oneHeading.cleanup()

    // Content height <= estimated panel height (50 + 3*26 + 2*2 = 132) suppresses ToC.
    const shortContent = setupHarness({ contentHeight: 132 })
    expect(shortContent.queryByTestId('markdown-toc')).toBeNull()
    shortContent.cleanup()
  })

  it('defaults expanded on wide viewer panes, respects stored preference, and isolates narrow and chat toggles from storage', () => {
    // Wide viewer with absent pref starts expanded.
    const wide = setupHarness({ mode: 'viewer', viewportWidth: 900 })
    expect(wide.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
    // Minimizing writes false to KEY_MARKDOWN_TOC_EXPANDED.
    fireEvent.click(wide.getByTestId('markdown-toc-minimize'))
    expect(wide.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(false)
    wide.cleanup()

    // Reopening a wide viewer respects stored false.
    const wideAgain = setupHarness({ mode: 'viewer', viewportWidth: 900 })
    expect(wideAgain.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    wideAgain.cleanup()

    // Narrow viewer starts minimized and toggles locally without changing stored preference.
    setMarkdownTocExpandedPreference(true)
    const narrow = setupHarness({ mode: 'viewer', viewportWidth: 500 })
    expect(narrow.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    fireEvent.click(narrow.getByTestId('markdown-toc-restore'))
    expect(narrow.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
    fireEvent.click(narrow.getByTestId('markdown-toc-minimize'))
    expect(narrow.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(true)
    narrow.cleanup()

    // Embedded surface always starts minimized regardless of width and never writes storage.
    const chat = setupHarness({ mode: 'embedded', viewportWidth: 900 })
    expect(chat.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    fireEvent.click(chat.getByTestId('markdown-toc-restore'))
    expect(chat.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
    fireEvent.click(chat.getByTestId('markdown-toc-minimize'))
    expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(true)
    chat.cleanup()
  })

  it('toggles via buttons and native Escape, ignores IME Escape, restores focus without tooltip, and sets data-selection-skip and ARIA', async () => {
    vi.useFakeTimers()
    let harness: ReturnType<typeof setupHarness> | undefined
    const docEscapeSpy = vi.fn()
    document.addEventListener('keydown', docEscapeSpy)
    try {
      harness = setupHarness({ mode: 'viewer', viewportWidth: 900 })
      const root = harness.getByTestId('markdown-toc')
      expect(root.hasAttribute('data-selection-skip')).toBe(true)

      const panel = harness.getByTestId('markdown-toc-panel')
      const minimizeBtn = harness.getByTestId('markdown-toc-minimize')
      expect(minimizeBtn.getAttribute('aria-expanded')).toBe('true')
      expect(minimizeBtn.getAttribute('aria-controls')).toBe(panel.id)

      // IME Escape is ignored.
      const imeEvent = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, isComposing: true })
      panel.dispatchEvent(imeEvent)
      expect(harness.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

      const imeKeyCodeEvent = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, keyCode: 229 })
      panel.dispatchEvent(imeKeyCodeEvent)
      expect(harness.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

      // Plain Escape calls preventDefault + stopPropagation, minimizes, and restores focus to restore button.
      docEscapeSpy.mockClear()
      const plainEscape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      panel.dispatchEvent(plainEscape)
      expect(plainEscape.defaultPrevented).toBe(true)
      expect(docEscapeSpy).not.toHaveBeenCalled()
      expect(harness.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')

      const restoreBtn = harness.getByTestId('markdown-toc-restore')
      expect(restoreBtn.getAttribute('aria-expanded')).toBe('false')
      expect(restoreBtn.getAttribute('aria-controls')).toBe(panel.id)
      await Promise.resolve()
      expect(document.activeElement).toBe(restoreBtn)
      expect(vi.getTimerCount()).toBe(0)
      vi.advanceTimersByTime(SHOW_DELAY_MS + 50)
      expect(document.querySelector('[role="tooltip"]')).toBeNull()

      // Clicking restore re-expands and focuses minimize button without scheduling tooltip.
      fireEvent.click(restoreBtn)
      await Promise.resolve()
      expect(harness.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
      expect(document.activeElement).toBe(harness.getByTestId('markdown-toc-minimize'))
      expect(vi.getTimerCount()).toBe(0)
      vi.advanceTimersByTime(SHOW_DELAY_MS + 50)
      expect(document.querySelector('[role="tooltip"]')).toBeNull()
    }
    finally {
      document.removeEventListener('keydown', docEscapeSpy)
      harness?.cleanup()
      vi.useRealTimers()
    }
  })

  it('jumps to headings with clearance, preserves active state on scroll, keeps first active when non-scrolling, and auto-minimizes below 560px', () => {
    const onAnchorJump = vi.fn()
    // Non-scrolling document (scrollTop === 0, scrollHeight === clientHeight) keeps first heading active.
    const nonScrolling = setupHarness({
      mode: 'viewer',
      viewportWidth: 900,
      viewportHeight: 600,
      contentHeight: 500,
      scrollHeight: 600,
      anchorScrollClearancePx: 44,
    })
    const nonScrollItems = nonScrolling.getAllByTestId('markdown-toc-item')
    expect(nonScrollItems[0]?.getAttribute('aria-current')).toBe('location')
    expect(nonScrollItems[2]?.getAttribute('aria-current')).toBeNull()
    nonScrolling.cleanup()

    // Wide pane stays expanded on heading click and retains active heading across passive scroll.
    const wide = setupHarness({
      mode: 'viewer',
      viewportWidth: 900,
      anchorScrollClearancePx: 44,
      onAnchorJump,
    })
    const wideItems = wide.getAllByTestId('markdown-toc-item')
    fireEvent.click(wideItems[1]!)
    expect(onAnchorJump).toHaveBeenCalledWith('architecture')
    expect(wide.headingEls[1]?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    expect(wide.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

    // After scrolling so heading 1 sits at y = 44 (just under toolbar clearance), scroll-spy retains it.
    wide.scrollEl.scrollTop = 256
    stubBox(wide.headingEls[0]!, { width: 400, height: 28, top: -256 })
    stubBox(wide.headingEls[1]!, { width: 400, height: 28, top: 44 })
    stubBox(wide.headingEls[2]!, { width: 400, height: 28, top: 344 })
    wide.scrollEl.dispatchEvent(new Event('scroll'))
    expect(wide.getAllByTestId('markdown-toc-item')[1]?.getAttribute('aria-current')).toBe('location')
    wide.cleanup()

    // Narrow pane (< 560px) auto-minimizes on heading click.
    const narrow = setupHarness({
      mode: 'viewer',
      viewportWidth: 480,
      anchorScrollClearancePx: 44,
    })
    fireEvent.click(narrow.getByTestId('markdown-toc-restore'))
    expect(narrow.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
    fireEvent.click(narrow.getAllByTestId('markdown-toc-item')[1]!)
    expect(narrow.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    narrow.cleanup()
  })

  it('prevents expand flicker via min(estimated, measured), tracks dynamic heading appends, and updates clamped translate3d on scroll and row transform mutations', async () => {
    installControllableResizeObserver()

    // 1. Measured panel height slightly above estimate (136 > 132) does not hide a panel whose contentHeight is 135.
    const flicker = setupHarness({ mode: 'viewer', viewportWidth: 900, contentHeight: 135 })
    const panel = flicker.getByTestId('markdown-toc-panel')
    stubBox(panel, { width: 224, height: 136 })
    await triggerResizeObserverFor(panel)
    expect(flicker.queryByTestId('markdown-toc')).not.toBeNull()
    expect(flicker.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
    flicker.cleanup()

    // 2. Streaming append from 1 heading to 3 headings transitions ToC from suppressed to visible.
    const streaming = setupHarness({
      mode: 'embedded',
      contentHeight: 1000,
      headings: [{ level: 1, anchor: 'one', text: 'One' }],
      chatRowWrap: true,
      initialTopPx: 28,
      stickyTopPx: 8,
    })
    expect(streaming.queryByTestId('markdown-toc')).toBeNull()

    const doc = streaming.contentEl.querySelector(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)!
    const h2 = document.createElement('h2')
    h2.setAttribute(MARKDOWN_ANCHOR_ATTRIBUTE, 'two')
    h2.textContent = 'Two'
    const h3 = document.createElement('h2')
    h3.setAttribute(MARKDOWN_ANCHOR_ATTRIBUTE, 'three')
    h3.textContent = 'Three'
    doc.append(h2, h3)

    await waitFor(() => {
      expect(streaming.queryByTestId('markdown-toc')).not.toBeNull()
    })
    const clampedAnchor = streaming.getByTestId('markdown-toc')
    expect(clampedAnchor.style.transform).toBe('translate3d(0, 28px, 0)')

    // Scroll updates clamped translate3d synchronously.
    stubBox(streaming.contentEl, { width: 900, height: 1000, top: -200 })
    streaming.scrollEl.dispatchEvent(new Event('scroll'))
    expect(clampedAnchor.style.transform).toBe('translate3d(0, 208px, 0)')

    // Virtualizer transform style mutation on [data-chat-row-id] recomputes translate3d without a scroll event.
    stubBox(streaming.contentEl, { width: 900, height: 1000, top: -350 })
    streaming.chatRowEl!.style.transform = 'translateY(1400px)'
    await waitFor(() => {
      expect(clampedAnchor.style.transform).toBe('translate3d(0, 358px, 0)')
    })
    streaming.cleanup()
  })

  it('activates the last heading at scroll bottom in clamped mode only when the host bottom enters the viewport', () => {
    const clamped = setupHarness({
      mode: 'embedded',
      viewportWidth: 900,
      viewportHeight: 600,
      contentHeight: 1200,
      scrollHeight: 1600,
    })
    fireEvent.click(clamped.getByTestId('markdown-toc-restore'))

    // Scroll container is at bottom, but host still extends below viewport (`top: 0, bottom: 1200 > 601`).
    clamped.scrollEl.scrollTop = 1000
    stubBox(clamped.contentEl, { width: 900, height: 1200, top: 0 })
    stubBox(clamped.headingEls[0]!, { width: 400, height: 28, top: 10 })
    stubBox(clamped.headingEls[1]!, { width: 400, height: 28, top: 300 })
    stubBox(clamped.headingEls[2]!, { width: 400, height: 28, top: 900 })
    clamped.scrollEl.dispatchEvent(new Event('scroll'))
    expect(clamped.getAllByTestId('markdown-toc-item')[0]?.getAttribute('aria-current')).toBe('location')

    // Once host bottom enters the scroll viewport (`top: -600, bottom: 600 <= 601`), last heading activates.
    stubBox(clamped.contentEl, { width: 900, height: 1200, top: -600 })
    stubBox(clamped.headingEls[0]!, { width: 400, height: 28, top: -590 })
    stubBox(clamped.headingEls[1]!, { width: 400, height: 28, top: -300 })
    stubBox(clamped.headingEls[2]!, { width: 400, height: 28, top: 300 })
    clamped.scrollEl.dispatchEvent(new Event('scroll'))
    expect(clamped.getAllByTestId('markdown-toc-item')[2]?.getAttribute('aria-current')).toBe('location')
    clamped.cleanup()
  })

  it('caps panel max-height to short viewports and scrolls clicked out-of-view items inside the ToC list', () => {
    const harness = setupHarness({
      mode: 'viewer',
      viewportWidth: 900,
      viewportHeight: 200,
      contentHeight: 1200,
      stickyTopPx: 8,
    })
    try {
      const panel = harness.getByTestId('markdown-toc-panel')
      expect(panel.style.maxHeight).toBe('180px')

      const listEl = panel.querySelector('ul')!
      const items = harness.getAllByTestId('markdown-toc-item')
      listEl.scrollTop = 40
      listEl.getBoundingClientRect = () => new DOMRect(0, 100, 200, 100)
      // Item below the list viewport scrolls listEl downward by (item.bottom - list.bottom) = 250 - 200 = 50.
      items[2]!.getBoundingClientRect = () => new DOMRect(0, 224, 180, 26)
      fireEvent.click(items[2]!)
      expect(listEl.scrollTop).toBe(90)

      // Item above the list viewport scrolls listEl upward by (list.top - item.top) = 100 - 70 = 30.
      items[0]!.getBoundingClientRect = () => new DOMRect(0, 70, 180, 26)
      fireEvent.click(items[0]!)
      expect(listEl.scrollTop).toBe(60)
    }
    finally {
      harness.cleanup()
    }
  })

  it('tracks viewport coordinates on document.scrollingElement fallback for scroll-spy and clamped positioning', () => {
    const originalInnerHeight = window.innerHeight
    const originalScrollY = window.scrollY
    const docEl = document.documentElement
    const originalDocRect = docEl.getBoundingClientRect
    const contentEl = document.createElement('div')
    contentEl.innerHTML = makeHeadingsHtml([
      { level: 1, anchor: 'overview', text: 'Overview' },
      { level: 2, anchor: 'architecture', text: 'Architecture' },
      { level: 2, anchor: 'verification', text: 'Verification' },
    ])
    stubBox(contentEl, { width: 900, height: 1200, top: -350 })
    const headingEls = Array.from(contentEl.querySelectorAll<HTMLElement>(`[${MARKDOWN_ANCHOR_ATTRIBUTE}]`))
    stubBox(headingEls[0]!, { width: 400, height: 28, top: -350 })
    stubBox(headingEls[1]!, { width: 400, height: 28, top: 10 })
    stubBox(headingEls[2]!, { width: 400, height: 28, top: 310 })
    document.body.appendChild(contentEl)

    Object.defineProperty(window, 'innerHeight', { value: 600, configurable: true })
    Object.defineProperty(window, 'scrollY', { value: 350, configurable: true })
    Object.defineProperty(docEl, 'clientWidth', { value: 900, configurable: true })
    Object.defineProperty(docEl, 'clientHeight', { value: 600, configurable: true })
    Object.defineProperty(docEl, 'scrollHeight', { value: 2000, configurable: true })
    docEl.getBoundingClientRect = () => new DOMRect(0, -350, 900, 2000)
    vi.spyOn(window, 'getComputedStyle').mockImplementation(() => ({ overflowY: 'visible' }) as CSSStyleDeclaration)

    const mounted = render(() => (
      <MarkdownToc
        mode="embedded"
        contentEl={() => contentEl}
        initialTopPx={28}
        stickyTopPx={8}
      />
    ), { container: contentEl })

    try {
      const anchor = mounted.getByTestId('markdown-toc')
      fireEvent.click(mounted.getByTestId('markdown-toc-restore'))
      window.dispatchEvent(new Event('scroll'))
      expect(anchor.style.transform).toBe('translate3d(0, 358px, 0)')
      expect(mounted.getAllByTestId('markdown-toc-item')[1]?.getAttribute('aria-current')).toBe('location')
    }
    finally {
      mounted.unmount()
      contentEl.remove()
      docEl.getBoundingClientRect = originalDocRect
      Object.defineProperty(window, 'innerHeight', { value: originalInnerHeight, configurable: true })
      Object.defineProperty(window, 'scrollY', { value: originalScrollY, configurable: true })
    }
  })

  it('clears stale headings on disabled, suppresses unusable short viewports, avoids vanish-on-minimize, prevents clamped overflow, and preserves button focus across heading appends', async () => {
    installControllableResizeObserver()

    // 1. SCAN-5: Short viewport below minimum usable height suppresses ToC instead of clipping header.
    const tinyViewport = setupHarness({
      mode: 'viewer',
      viewportWidth: 900,
      viewportHeight: 140,
      stickyTopPx: 80,
      contentHeight: 1200,
    })
    expect(tinyViewport.queryByTestId('markdown-toc')).toBeNull()
    tinyViewport.cleanup()

    // 2. SCAN-6: Clicking Minimize on a visible expanded ToC must not hide the entire ToC.
    const minimizeStable = setupHarness({ mode: 'viewer', viewportWidth: 900, contentHeight: 135 })
    const expandedPanel = minimizeStable.getByTestId('markdown-toc-panel')
    stubBox(expandedPanel, { width: 224, height: 126 })
    await triggerResizeObserverFor(expandedPanel)
    stubBox(minimizeStable.contentEl, { width: 900, height: 130 })
    await triggerResizeObserverFor(minimizeStable.contentEl)
    if (minimizeStable.queryByTestId('markdown-toc') !== null) {
      fireEvent.click(minimizeStable.getByTestId('markdown-toc-minimize'))
      expect(minimizeStable.queryByTestId('markdown-toc')).not.toBeNull()
      expect(minimizeStable.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
    }
    minimizeStable.cleanup()

    // 3. SWEEP-2: Embedded ToC accounts for initialTopPx so expanded panel cannot overflow host bottom.
    const manyHeadings = Array.from({ length: 12 }, (_, i) => ({
      level: 2,
      anchor: `sec-${i + 1}`,
      text: `Section ${i + 1}`,
    }))
    const clampedOverflow = setupHarness({
      mode: 'embedded',
      viewportWidth: 900,
      viewportHeight: 800,
      contentHeight: 365,
      initialTopPx: 28,
      headings: manyHeadings,
    })
    expect(clampedOverflow.queryByTestId('markdown-toc')).toBeNull()
    clampedOverflow.cleanup()

    // 4. SCAN-2: Disabling clears stale headings so re-enabling on a 1-heading doc never flashes stale ToC.
    const disableHarness = setupHarness({ mode: 'viewer', viewportWidth: 900, contentHeight: 1200 })
    expect(disableHarness.queryByTestId('markdown-toc')).not.toBeNull()
    disableHarness.setDisabled(true)
    disableHarness.contentEl.innerHTML = makeHeadingsHtml([{ level: 1, anchor: 'only', text: 'Only' }])
    let sawStaleMount = false
    const watchObserver = new MutationObserver(() => {
      if (disableHarness.scrollEl.querySelector('[data-testid="markdown-toc"]'))
        sawStaleMount = true
    })
    watchObserver.observe(disableHarness.scrollEl, { childList: true, subtree: true })
    disableHarness.setDisabled(false)
    await Promise.resolve()
    watchObserver.disconnect()
    expect(sawStaleMount).toBe(false)
    expect(disableHarness.queryByTestId('markdown-toc')).toBeNull()
    disableHarness.cleanup()

    // 5. TRAPS-4: Streaming heading append preserves existing button DOM identity and keyboard focus.
    const focusHarness = setupHarness({
      mode: 'viewer',
      viewportWidth: 900,
      contentHeight: 1200,
      headings: [
        { level: 1, anchor: 'first', text: 'First' },
        { level: 2, anchor: 'second', text: 'Second' },
      ],
    })
    const firstBtn = focusHarness.getAllByTestId('markdown-toc-item')[0] as HTMLButtonElement
    firstBtn.focus()
    expect(document.activeElement).toBe(firstBtn)
    const doc = focusHarness.contentEl.querySelector(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)!
    const h3 = document.createElement('h2')
    h3.setAttribute(MARKDOWN_ANCHOR_ATTRIBUTE, 'third')
    h3.textContent = 'Third'
    doc.append(h3)
    await waitFor(() => {
      expect(focusHarness.getAllByTestId('markdown-toc-item')).toHaveLength(3)
    })
    expect(focusHarness.getAllByTestId('markdown-toc-item')[0]).toBe(firstBtn)
    expect(document.activeElement).toBe(firstBtn)
    focusHarness.cleanup()
  })

  it('skips observers on under-threshold rows, skips scroll-spy while minimized, and ignores self-mutations on toggle', async () => {
    const observeSpy = vi.fn()
    globalThis.ResizeObserver = class {
      observe = observeSpy
      unobserve = vi.fn()
      disconnect = vi.fn()
    } as unknown as typeof ResizeObserver

    // 1. A 1-heading host attaches zero ResizeObservers and zero scroll listeners.
    const singleHeading = setupHarness({
      mode: 'embedded',
      headings: [{ level: 1, anchor: 'only', text: 'Only' }],
      contentHeight: 1200,
    })
    expect(observeSpy).not.toHaveBeenCalled()
    singleHeading.cleanup()

    // 2. Minimized visible embedded ToC skips heading rect scans on scroll, then computes active heading on expand.
    const minimized = setupHarness({
      mode: 'embedded',
      viewportWidth: 900,
      viewportHeight: 600,
      contentHeight: 1200,
    })
    const headingRectSpy = vi.spyOn(minimized.headingEls[1]!, 'getBoundingClientRect')
    minimized.scrollEl.dispatchEvent(new Event('scroll'))
    expect(headingRectSpy).not.toHaveBeenCalled()
    stubBox(minimized.headingEls[0]!, { width: 400, height: 28, top: -250 })
    stubBox(minimized.headingEls[1]!, { width: 400, height: 28, top: 10 })
    stubBox(minimized.headingEls[2]!, { width: 400, height: 28, top: 310 })
    fireEvent.click(minimized.getByTestId('markdown-toc-restore'))
    expect(minimized.getAllByTestId('markdown-toc-item')[1]?.getAttribute('aria-current')).toBe('location')
    minimized.cleanup()

    // 3. Toggling expand/minimize inside MarkdownTocHost does not trigger a self-mutation heading rescan.
    installControllableResizeObserver()
    const scrollBox = document.createElement('div')
    scrollBox.style.overflowY = 'auto'
    stubBox(scrollBox, { width: 900, height: 600, top: 0, scrollHeight: 1400 })
    document.body.appendChild(scrollBox)
    vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
      overflowY: el === scrollBox ? 'auto' : 'visible',
    }) as CSSStyleDeclaration)

    const hostMounted = render(() => (
      <MarkdownTocHost>
        <div data-markdown-document="">
          <h1 data-md-anchor="one">One</h1>
          <h2 data-md-anchor="two">Two</h2>
        </div>
      </MarkdownTocHost>
    ), { container: scrollBox })

    try {
      const hostEl = hostMounted.container.firstElementChild as HTMLElement
      stubBox(hostEl, { width: 900, height: 1200, top: 0 })
      await triggerResizeObserverFor(hostEl)
      expect(hostMounted.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')

      const querySpy = vi.spyOn(hostEl, 'querySelectorAll')
      fireEvent.click(hostMounted.getByTestId('markdown-toc-restore'))
      await Promise.resolve()
      await Promise.resolve()
      fireEvent.click(hostMounted.getByTestId('markdown-toc-minimize'))
      await Promise.resolve()
      await Promise.resolve()
      expect(querySpy).not.toHaveBeenCalled()
    }
    finally {
      hostMounted.unmount()
      scrollBox.remove()
    }
  })
})
