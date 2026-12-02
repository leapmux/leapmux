import { register } from 'pele/core'
import flowchart from 'pele/diagrams/flowchart'
import sequence from 'pele/diagrams/sequence'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { stubBoundingRect } from '~/test-support/pointer'
import { bootSiteMermaidCards, initSiteMermaidCards } from './mermaidCard'

function buildCardHtml(source: string, dims?: { w: number, h: number }): string {
  const escaped = source
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
  const styleAttr = dims
    ? ` style="--lm-mermaid-w:${dims.w};--lm-mermaid-h:${dims.h}"`
    : ''
  return [
    '<figure class="lm-mermaid-card" data-lm-mermaid-card data-lm-mermaid-state="pending">',
    '  <div class="lm-mermaid-header" data-pagefind-ignore>',
    '    <div class="lm-mermaid-segmented" role="radiogroup" aria-label="Diagram view">',
    '      <button type="button" class="lm-mermaid-segment" role="radio" aria-checked="true" tabindex="0" data-lm-mermaid-view="diagram">Diagram</button>',
    '      <button type="button" class="lm-mermaid-segment" role="radio" aria-checked="false" tabindex="-1" data-lm-mermaid-view="source">Source</button>',
    '    </div>',
    '    <div class="lm-mermaid-actions">',
    '      <button type="button" class="lm-mermaid-action-btn" data-lm-mermaid-copy aria-label="Copy source" title="Copy source"></button>',
    '      <button type="button" class="lm-mermaid-action-btn" data-lm-mermaid-download aria-label="Download SVG" title="Download SVG" hidden></button>',
    '      <button type="button" class="lm-mermaid-action-btn" data-lm-mermaid-expand aria-label="Expand diagram" title="Expand diagram" hidden></button>',
    '    </div>',
    '  </div>',
    `  <div class="lm-mermaid-stage" data-lm-mermaid-stage data-pagefind-ignore${styleAttr}></div>`,
    '  <div class="lm-mermaid-error" data-lm-mermaid-error role="alert" data-pagefind-ignore hidden></div>',
    `  <div class="lm-mermaid-source" data-lm-mermaid-source><pre data-lm-mermaid-source-text><code>${escaped}</code></pre></div>`,
    '</figure>',
  ].join('\n')
}

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve()
  await Promise.resolve()
  await Promise.resolve()
}

interface ShowModalCall {
  dialog: HTMLDialogElement
  surfaceTouchAction: string
  surfaceTransformOrigin: string
}

function installDialogPolyfill() {
  const originalShowModal = HTMLDialogElement.prototype.showModal
  const originalClose = HTMLDialogElement.prototype.close
  const showModalCalls: ShowModalCall[] = []
  const closeCalls: HTMLDialogElement[] = []
  let deferCloseEvent = false
  let pendingCloseDispatch: (() => void) | null = null

  const stubDialogRects = (dialog: HTMLDialogElement, width: number, height: number) => {
    const viewport = dialog.querySelector<HTMLElement>('[data-lm-panzoom-viewport]')
    const stage = dialog.querySelector<HTMLElement>('[data-lm-panzoom-stage]')
    const surface = dialog.querySelector<HTMLElement>('[data-lm-panzoom-surface]')
    if (viewport)
      stubBoundingRect(viewport, width, height)
    if (stage)
      stubBoundingRect(stage, width, height)
    if (surface)
      stubBoundingRect(surface, width, height)
  }

  HTMLDialogElement.prototype.showModal = function showModal(this: HTMLDialogElement) {
    if (this.open)
      throw new DOMException('Dialog is already open', 'InvalidStateError')
    const surface = this.querySelector<HTMLElement>('[data-lm-panzoom-surface]')
    showModalCalls.push({
      dialog: this,
      surfaceTouchAction: surface?.style.touchAction ?? '',
      surfaceTransformOrigin: surface?.style.transformOrigin ?? '',
    })
    this.setAttribute('open', '')
    stubDialogRects(this, 800, 600)
  }

  HTMLDialogElement.prototype.close = function close(this: HTMLDialogElement) {
    closeCalls.push(this)
    this.removeAttribute('open')
    stubDialogRects(this, 0, 0)
    const fire = () => this.dispatchEvent(new Event('close'))
    if (deferCloseEvent)
      pendingCloseDispatch = fire
    else
      fire()
  }

  return {
    showModalCalls,
    closeCalls,
    setDeferCloseEvent: (defer: boolean) => { deferCloseEvent = defer },
    flushPendingClose: () => {
      const fn = pendingCloseDispatch
      pendingCloseDispatch = null
      fn?.()
    },
    restore: () => {
      HTMLDialogElement.prototype.showModal = originalShowModal
      HTMLDialogElement.prototype.close = originalClose
    },
  }
}

describe('site mermaidCard controller', () => {
  let cleanups: Array<() => void> = []

  beforeAll(() => {
    register(flowchart)
    register(sequence)
  })

  beforeEach(() => {
    cleanups = []
    document.body.innerHTML = ''
    delete window.__lmMermaidCardsWired
  })

  afterEach(() => {
    for (const cleanup of cleanups)
      cleanup()
    document.body.innerHTML = ''
    delete window.__lmMermaidCardsWired
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('renders valid flowchart (with /docs/ and https:// links) and sequence diagrams, toggles Diagram/Source via clicks and arrow keys, and handles Copy and Download in both views', async () => {
    const flowSource = [
      'flowchart LR',
      '  A["Install"] --> B["Hub"]',
      '  click A "/docs/reference/troubleshooting/install-and-desktop/"',
      '  click B "https://example.com/hub"',
    ].join('\n')
    const seqSource = [
      'sequenceDiagram',
      '  Client->>Hub: Hello',
      '  Hub-->>Client: Ready',
    ].join('\n')

    document.body.innerHTML = buildCardHtml(flowSource, { w: 400, h: 160 }) + buildCardHtml(seqSource, { w: 360, h: 200 })

    const cleanup = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup)
    await flushMicrotasks()

    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    expect(cards).toHaveLength(2)

    const [flowCard, seqCard] = cards as [HTMLElement, HTMLElement]
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(seqCard.dataset.lmMermaidState).toBe('diagram')

    const flowSvg = flowCard.querySelector<SVGSVGElement>('[data-lm-mermaid-stage] svg')
    expect(flowSvg).not.toBeNull()
    expect(flowSvg?.hasAttribute('data-selectable-svg')).toBe(true)
    const siteLink = flowSvg?.querySelector('a[href="/docs/reference/troubleshooting/install-and-desktop/"]')
    expect(siteLink).not.toBeNull()
    expect(siteLink?.hasAttribute('target')).toBe(false)
    const extLink = flowSvg?.querySelector('a[href="https://example.com/hub"]')
    expect(extLink).not.toBeNull()
    expect(extLink?.getAttribute('target')).toBe('_blank')
    expect(extLink?.getAttribute('rel')).toBe('noopener noreferrer')

    expect(seqCard.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()

    const diagramRadio = flowCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="diagram"]')!
    const sourceRadio = flowCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!
    const copyBtn = flowCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
    const downloadBtn = flowCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-download]')!
    const expandBtn = flowCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!

    expect(downloadBtn.hidden).toBe(false)
    expect(expandBtn.hidden).toBe(false)

    // Toggle Diagram -> Source -> Diagram via clicks and roving keyboard navigation.
    sourceRadio.click()
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
    expect(sourceRadio.tabIndex).toBe(0)
    expect(diagramRadio.getAttribute('aria-checked')).toBe('false')
    expect(diagramRadio.tabIndex).toBe(-1)

    diagramRadio.click()
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(diagramRadio.getAttribute('aria-checked')).toBe('true')
    expect(diagramRadio.tabIndex).toBe(0)
    expect(sourceRadio.getAttribute('aria-checked')).toBe('false')
    expect(sourceRadio.tabIndex).toBe(-1)

    diagramRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
    expect(document.activeElement).toBe(sourceRadio)

    sourceRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(diagramRadio.getAttribute('aria-checked')).toBe('true')
    expect(document.activeElement).toBe(diagramRadio)

    diagramRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(document.activeElement).toBe(sourceRadio)

    sourceRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }))
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(document.activeElement).toBe(diagramRadio)

    diagramRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(document.activeElement).toBe(sourceRadio)

    sourceRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(document.activeElement).toBe(diagramRadio)

    // Copy via navigator.clipboard.writeText.
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    copyBtn.click()
    await flushMicrotasks()
    expect(writeText).toHaveBeenCalledWith(flowSource)
    expect(copyBtn.getAttribute('aria-label')).toBe('Copied')
    expect(copyBtn.classList.contains('is-copied')).toBe(true)

    // Copy fallback via <textarea> when clipboard rejects.
    const execCommand = vi.fn().mockReturnValue(true)
    ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = execCommand
    writeText.mockRejectedValueOnce(new Error('denied'))
    copyBtn.click()
    await flushMicrotasks()
    expect(execCommand).toHaveBeenCalledWith('copy')

    // Download from Diagram view and Source view.
    const blobs: Blob[] = []
    vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
      blobs.push(blob as Blob)
      return `blob:dl-${blobs.length}`
    })
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    downloadBtn.click()
    expect(blobs).toHaveLength(1)
    expect(await blobs[0]!.text()).toContain('<rect ')

    sourceRadio.click()
    downloadBtn.click()
    expect(blobs).toHaveLength(2)
    expect(await blobs[1]!.text()).toContain('<svg ')
  })

  it('handles invalid syntax and empty source by showing error banner, disabling Diagram radio, and keeping Source active', async () => {
    document.body.innerHTML = buildCardHtml('not-a-valid-diagram %%%') + buildCardHtml('   \n  ')

    const cleanup = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup)
    await flushMicrotasks()

    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    for (const card of cards) {
      expect(card.dataset.lmMermaidState).toBe('error')
      const errorEl = card.querySelector<HTMLElement>('[data-lm-mermaid-error]')!
      const diagramRadio = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="diagram"]')!
      const sourceRadio = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!
      const downloadBtn = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-download]')!
      const expandBtn = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!

      expect(errorEl.hidden).toBe(false)
      expect(errorEl.getAttribute('role')).toBe('alert')
      expect(errorEl.textContent).toContain('Could not render diagram')
      expect(diagramRadio.getAttribute('aria-disabled')).toBe('true')
      expect(diagramRadio.tabIndex).toBe(-1)
      expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
      expect(sourceRadio.tabIndex).toBe(0)
      expect(downloadBtn.hidden).toBe(true)
      expect(expandBtn.hidden).toBe(true)

      // Click and arrow-key attempts to switch back to Diagram are rejected.
      diagramRadio.click()
      expect(card.dataset.lmMermaidState).toBe('error')
      sourceRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
      expect(card.dataset.lmMermaidState).toBe('error')
      expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
    }
  })

  it('preserves explicit Source selection during pending fonts, flushes on beforeprint, recovers from stalled or rejected fonts, and avoids double init', async () => {
    vi.useFakeTimers()

    // 1. Explicit Source selection before fonts resolve stays in Source.
    document.body.innerHTML = buildCardHtml('flowchart LR\n  A --> B')
    let resolveFonts!: () => void
    const pendingFonts = new Promise<void>((resolve) => {
      resolveFonts = resolve
    })
    const cleanup1 = initSiteMermaidCards(document, {
      waitForFonts: () => pendingFonts,
      fontTimeoutMs: 5000,
    })
    cleanups.push(cleanup1)

    // Repeat call on same card does not rebind, render early, or duplicate listeners.
    const cleanupDup = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanupDup)
    await flushMicrotasks()

    const card = document.querySelector<HTMLElement>('[data-lm-mermaid-card]')!
    expect(card.querySelector('[data-lm-mermaid-stage] svg')).toBeNull()

    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const copyBtn = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
    copyBtn.click()
    await flushMicrotasks()
    expect(writeText).toHaveBeenCalledTimes(1)

    const sourceRadio = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!
    sourceRadio.click()
    expect(card.dataset.lmMermaidState).toBe('source')

    resolveFonts()
    await flushMicrotasks()
    expect(card.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
    expect(card.dataset.lmMermaidState).toBe('source')
    expect(sourceRadio.getAttribute('aria-checked')).toBe('true')

    // 2. beforeprint flushes pending cards immediately while fonts are still stalled.
    cleanup1()
    document.body.innerHTML = buildCardHtml('flowchart LR\n  P --> Q')
    const stalledPromise = new Promise<void>(() => {})
    const cleanup2 = initSiteMermaidCards(document, {
      waitForFonts: () => stalledPromise,
      fontTimeoutMs: 10_000,
    })
    cleanups.push(cleanup2)
    expect(document.querySelector('[data-lm-mermaid-stage] svg')).toBeNull()
    window.dispatchEvent(new Event('beforeprint'))
    expect(document.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
    expect(document.querySelector<HTMLElement>('[data-lm-mermaid-card]')?.dataset.lmMermaidState).toBe('diagram')

    // 3. Stalled fonts render once fontTimeoutMs elapses.
    cleanup2()
    document.body.innerHTML = buildCardHtml('flowchart LR\n  T --> U')
    const cleanup3 = initSiteMermaidCards(document, {
      waitForFonts: () => stalledPromise,
      fontTimeoutMs: 1500,
    })
    cleanups.push(cleanup3)
    vi.advanceTimersByTime(1500)
    expect(document.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()

    // 4. Rejected waitForFonts still renders cleanly.
    cleanup3()
    document.body.innerHTML = buildCardHtml('flowchart LR\n  R --> S')
    const cleanup4 = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.reject(new Error('font load failed')),
      fontTimeoutMs: 10_000,
    })
    cleanups.push(cleanup4)
    await flushMicrotasks()
    expect(document.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
  })

  it('opens shared <dialog> via showModal before PanZoom init, wires toolbar/copy/download/links, handles rapid reopen with stale async close, and supports missing dialog.close', async () => {
    const polyfill = installDialogPolyfill()
    try {
      const flow1 = [
        'flowchart LR',
        '  A["Docs"] --> B["External"]',
        '  click A "/docs/reference/troubleshooting/install-and-desktop/"',
        '  click B "https://example.com/ext"',
      ].join('\n')
      const flow2 = 'flowchart TD\n  X --> Y'

      document.body.innerHTML = buildCardHtml(flow1) + buildCardHtml(flow2)
      const cleanup = initSiteMermaidCards(document, {
        waitForFonts: () => Promise.resolve(),
      })
      cleanups.push(cleanup)
      await flushMicrotasks()

      const [card1, card2] = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]')) as [HTMLElement, HTMLElement]
      const expand1 = card1.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
      const expand2 = card2.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!

      // Expand card 1 -> showModal() runs before PanZoom sets inline styles or measures the viewport.
      expand1.click()
      const dialog = document.querySelector<HTMLDialogElement>('dialog.lm-panzoom-dialog')!
      expect(dialog).not.toBeNull()
      expect(polyfill.showModalCalls).toHaveLength(1)
      expect(polyfill.showModalCalls[0]).toEqual({
        dialog,
        surfaceTouchAction: '',
        surfaceTransformOrigin: '',
      })
      expect(dialog.open).toBe(true)

      const stage = dialog.querySelector<HTMLElement>('[data-lm-panzoom-stage]')!
      const surface = dialog.querySelector<HTMLElement>('[data-lm-panzoom-surface]')!
      expect(surface.style.touchAction).toBe('none')
      expect(surface.style.transformOrigin).toBe('50% 50%')

      const labelEl = dialog.querySelector<HTMLElement>('[data-lm-panzoom-label]')!
      const initialFitLabel = labelEl.textContent
      expect(initialFitLabel).toMatch(/^\d+(?:\.\d+)?%$/)
      expect(initialFitLabel).not.toBe('100%')
      const zoomInBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-in]')!
      const zoomOutBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-out]')!
      const fitBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-fit]')!
      const actualBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-actual]')!
      const dialogCopyBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-copy]')!
      const dialogDownloadBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-download]')!
      const closeBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-close]')!

      actualBtn.click()
      expect(labelEl.textContent).toBe('100%')
      zoomInBtn.click()
      expect(labelEl.textContent).toBe('125%')
      zoomOutBtn.click()
      expect(labelEl.textContent).toBe('100%')
      fitBtn.click()
      expect(labelEl.textContent).toBe(initialFitLabel)

      // Fallback <textarea> copy inside open modal <dialog> appends textarea inside <dialog>.
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: undefined,
      })
      let textareaParent: Node | null = null
      ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = vi.fn(() => {
        const ta = dialog.querySelector('textarea')
        textareaParent = ta?.parentNode ?? null
        return true
      })
      const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout')
      const clearTimeoutSpy = vi.spyOn(globalThis, 'clearTimeout')
      dialogCopyBtn.click()
      expect(textareaParent).toBe(dialog)
      expect(dialogCopyBtn.getAttribute('aria-label')).toBe('Copied')
      expect(dialogCopyBtn.classList.contains('is-copied')).toBe(true)
      expect(dialogCopyBtn.innerHTML).toContain('M20 6 9 17l-5-5')
      expect(dialogCopyBtn.innerHTML).not.toContain('<rect')
      expect(setTimeoutSpy).toHaveBeenCalledTimes(1)
      const card1CopyTimerId = setTimeoutSpy.mock.results[0]?.value
      expect(card1CopyTimerId).toBeDefined()

      // Download inside dialog.
      const blobs: Blob[] = []
      vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
        blobs.push(blob as Blob)
        return `blob:dialog-${blobs.length}`
      })
      vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
      vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
      dialogDownloadBtn.click()
      expect(blobs).toHaveLength(1)

      // Rapid reopen with deferred asynchronous `close` event from Chromium:
      // 1) Close card 1 (queuing stale async `close` event).
      // 2) Immediately open card 2 before the stale `close` event fires -> cancels timer and resets Copy button label + icon immediately.
      // 3) Fire stale `close` event while `dialog.open === true` -> ignored, session 2 stays intact.
      // 4) Click Copy on card 2, then close via [X] -> cancels Copy timer, resets Copy button, destroys PanZoom, and restores focus to expand2.
      polyfill.setDeferCloseEvent(true)
      closeBtn.click()
      expect(dialog.open).toBe(false)

      clearTimeoutSpy.mockClear()
      expand2.click()
      expect(dialog.open).toBe(true)
      expect(polyfill.showModalCalls).toHaveLength(2)
      expect(polyfill.showModalCalls[1]).toEqual({
        dialog,
        surfaceTouchAction: '',
        surfaceTransformOrigin: '',
      })
      expect(clearTimeoutSpy).toHaveBeenCalledWith(card1CopyTimerId)
      expect(dialogCopyBtn.getAttribute('aria-label')).toBe('Copy source')
      expect(dialogCopyBtn.classList.contains('is-copied')).toBe(false)
      expect(dialogCopyBtn.innerHTML).toContain('<rect')
      expect(dialogCopyBtn.innerHTML).not.toContain('M20 6 9 17l-5-5')
      expect(surface.style.touchAction).toBe('none')
      expect(surface.style.transformOrigin).toBe('50% 50%')

      // Stale `close` arrives while dialog is already open for card 2.
      polyfill.flushPendingClose()
      expect(dialog.open).toBe(true)
      expect(surface.querySelector('svg')).not.toBeNull()
      expect(surface.style.touchAction).toBe('none')
      const openKeyZoom = new KeyboardEvent('keydown', { key: '+', bubbles: true, cancelable: true })
      dialog.dispatchEvent(openKeyZoom)
      expect(openKeyZoom.defaultPrevented).toBe(true)

      // Arm a Copy timer on card 2 before real close via [X].
      setTimeoutSpy.mockClear()
      dialogCopyBtn.click()
      expect(dialogCopyBtn.getAttribute('aria-label')).toBe('Copied')
      expect(dialogCopyBtn.classList.contains('is-copied')).toBe(true)
      expect(dialogCopyBtn.innerHTML).toContain('M20 6 9 17l-5-5')
      expect(setTimeoutSpy).toHaveBeenCalledTimes(1)
      const card2CopyTimerId = setTimeoutSpy.mock.results[0]?.value
      expect(card2CopyTimerId).toBeDefined()

      // Real close of card 2 clears the Copy timer, resets the Copy button, destroys PanZoom, and restores focus to expand2.
      clearTimeoutSpy.mockClear()
      polyfill.setDeferCloseEvent(false)
      closeBtn.click()
      expect(dialog.open).toBe(false)
      expect(clearTimeoutSpy).toHaveBeenCalledWith(card2CopyTimerId)
      expect(dialogCopyBtn.getAttribute('aria-label')).toBe('Copy source')
      expect(dialogCopyBtn.classList.contains('is-copied')).toBe(false)
      expect(dialogCopyBtn.innerHTML).toContain('<rect')
      expect(dialogCopyBtn.innerHTML).not.toContain('M20 6 9 17l-5-5')
      expect(surface.style.touchAction).toBe('')
      expect(surface.style.transformOrigin).toBe('')
      expect(stage.style.touchAction).toBe('')
      const closedKeyZoom = new KeyboardEvent('keydown', { key: '+', bubbles: true, cancelable: true })
      dialog.dispatchEvent(closedKeyZoom)
      expect(closedKeyZoom.defaultPrevented).toBe(false)
      expect(document.activeElement).toBe(expand2)
      expect(surface.querySelector('svg')).toBeNull()

      setTimeoutSpy.mockRestore()
      clearTimeoutSpy.mockRestore()

      // SVG links inside dialog:
      // - Cmd/Ctrl click on /docs/... preserves default behavior and keeps dialog open.
      // - Clicking https://... preserves default behavior and keeps dialog open.
      // - Unmodified primary click on /docs/... closes dialog WITHOUT preventDefault() and skips Expand focus restore.
      expand1.click()
      const siteAnchor = surface.querySelector<SVGElement>('a[href="/docs/reference/troubleshooting/install-and-desktop/"]')!
      const extAnchor = surface.querySelector<SVGElement>('a[href="https://example.com/ext"]')!

      const modClick = new MouseEvent('click', {
        bubbles: true,
        cancelable: true,
        button: 0,
        metaKey: true,
      })
      siteAnchor.dispatchEvent(modClick)
      expect(modClick.defaultPrevented).toBe(false)
      expect(dialog.open).toBe(true)

      const ctrlClick = new MouseEvent('click', {
        bubbles: true,
        cancelable: true,
        button: 0,
        ctrlKey: true,
      })
      siteAnchor.dispatchEvent(ctrlClick)
      expect(ctrlClick.defaultPrevented).toBe(false)
      expect(dialog.open).toBe(true)

      const extClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
      extAnchor.dispatchEvent(extClick)
      expect(extClick.defaultPrevented).toBe(false)
      expect(dialog.open).toBe(true)

      // Focus something other than expand1 so we prove focus is NOT restored to expand1.
      const focusSink = document.createElement('button')
      document.body.appendChild(focusSink)
      focusSink.focus()
      const navClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
      siteAnchor.dispatchEvent(navClick)
      expect(navClick.defaultPrevented).toBe(false)
      expect(dialog.open).toBe(false)
      expect(document.activeElement).not.toBe(expand1)

      // Closing when HTMLDialogElement.prototype.close is absent removes `open` and runs teardown + restores focus.
      expand1.click()
      expect(dialog.open).toBe(true)
      expect(surface.style.touchAction).toBe('none')
      ;(dialog as unknown as { close?: unknown }).close = undefined
      closeBtn.click()
      expect(dialog.hasAttribute('open')).toBe(false)
      expect(surface.querySelector('svg')).toBeNull()
      expect(surface.style.touchAction).toBe('')
      expect(document.activeElement).toBe(expand1)
    }
    finally {
      polyfill.restore()
    }
  })

  it('boots once via DOMContentLoaded when readyState is loading and ignores repeat calls', async () => {
    document.body.innerHTML = buildCardHtml('flowchart LR\n  Boot --> Done')
    const originalReadyState = Object.getOwnPropertyDescriptor(document, 'readyState')
    Object.defineProperty(document, 'readyState', {
      configurable: true,
      get: () => 'loading',
    })
    const addEventListenerSpy = vi.spyOn(document, 'addEventListener')
    try {
      bootSiteMermaidCards()
      bootSiteMermaidCards()
      const domContentLoadedCalls = addEventListenerSpy.mock.calls.filter(([type]) => type === 'DOMContentLoaded')
      expect(domContentLoadedCalls).toHaveLength(1)
      expect(document.querySelector('[data-lm-mermaid-card]')?.hasAttribute('data-lm-mermaid-bound')).toBe(false)

      document.dispatchEvent(new Event('DOMContentLoaded'))
      await flushMicrotasks()
      expect(document.querySelector('[data-lm-mermaid-card]')?.hasAttribute('data-lm-mermaid-bound')).toBe(true)
      expect(document.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
    }
    finally {
      if (originalReadyState)
        Object.defineProperty(document, 'readyState', originalReadyState)
      else
        delete (document as unknown as Record<string, unknown>).readyState
    }
  })
})
