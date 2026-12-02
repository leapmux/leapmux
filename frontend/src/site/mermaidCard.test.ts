import type { RenderOptions, RenderResult } from 'pele/core'
import { register } from 'pele/core'
import flowchart from 'pele/diagrams/flowchart'
import sequence from 'pele/diagrams/sequence'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { spyOnBlobDownloads } from '~/test-support/blobDownload'
import { stubBoundingRect } from '~/test-support/pointer'
import { bootSiteMermaidCards, initSiteMermaidCards } from './mermaidCard'
import { MERMAID_CARD_ICONS } from './mermaidIcons'

const { renderSpy, invokeRealRender, setRealRender } = vi.hoisted(() => {
  let realRender: ((source: Parameters<typeof import('pele/core').render>[0], options?: RenderOptions) => RenderResult) | null = null
  const invoke = (
    source: Parameters<typeof import('pele/core').render>[0],
    options?: RenderOptions,
  ): RenderResult => {
    if (!realRender)
      throw new Error('pele/core real render not initialized')
    return realRender(source, options)
  }
  const spy = vi.fn(invoke)
  return {
    renderSpy: spy,
    invokeRealRender: invoke,
    setRealRender: (fn: typeof invoke) => {
      realRender = fn
    },
  }
})

vi.mock('pele/core', async (importOriginal) => {
  const actual = await importOriginal<typeof import('pele/core')>()
  setRealRender(actual.render)
  return {
    ...actual,
    render: (...args: Parameters<typeof actual.render>) => renderSpy(...args),
  }
})

function parseNormalizedHtml(markup: string): string {
  const host = document.createElement('div')
  host.innerHTML = markup
  return host.innerHTML
}

function makeFakeRenderResult(width: number, height = 200): RenderResult {
  return {
    svg: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}"><rect x="0" y="0" width="${width}" height="${height}"/></svg>`,
    width,
    height,
    links: [],
    type: 'flowchart',
    mermaidType: 'flowchart-v2',
  }
}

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
  for (let i = 0; i < 6; i++)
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
  let originalClipboard: PropertyDescriptor | undefined
  let originalExecCommand: PropertyDescriptor | undefined

  beforeAll(() => {
    register(flowchart)
    register(sequence)
  })

  beforeEach(() => {
    cleanups = []
    renderSpy.mockReset()
    renderSpy.mockImplementation(invokeRealRender)
    originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    originalExecCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
    document.body.innerHTML = ''
    delete window.__lmMermaidCardsWired
  })

  afterEach(() => {
    for (const cleanup of cleanups)
      cleanup()
    if (originalClipboard)
      Object.defineProperty(navigator, 'clipboard', originalClipboard)
    else
      delete (navigator as unknown as Record<string, unknown>).clipboard
    if (originalExecCommand)
      Object.defineProperty(document, 'execCommand', originalExecCommand)
    else
      delete (document as unknown as Record<string, unknown>).execCommand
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

    const arrowRight = new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true })
    diagramRadio.dispatchEvent(arrowRight)
    expect(arrowRight.defaultPrevented).toBe(true)
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
    expect(document.activeElement).toBe(sourceRadio)

    const arrowLeft = new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true })
    sourceRadio.dispatchEvent(arrowLeft)
    expect(arrowLeft.defaultPrevented).toBe(true)
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(diagramRadio.getAttribute('aria-checked')).toBe('true')
    expect(document.activeElement).toBe(diagramRadio)

    const arrowDown = new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })
    diagramRadio.dispatchEvent(arrowDown)
    expect(arrowDown.defaultPrevented).toBe(true)
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(document.activeElement).toBe(sourceRadio)

    const arrowUp = new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true })
    sourceRadio.dispatchEvent(arrowUp)
    expect(arrowUp.defaultPrevented).toBe(true)
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(document.activeElement).toBe(diagramRadio)

    const endKey = new KeyboardEvent('keydown', { key: 'End', bubbles: true, cancelable: true })
    diagramRadio.dispatchEvent(endKey)
    expect(endKey.defaultPrevented).toBe(true)
    expect(flowCard.dataset.lmMermaidState).toBe('source')
    expect(document.activeElement).toBe(sourceRadio)

    const homeKey = new KeyboardEvent('keydown', { key: 'Home', bubbles: true, cancelable: true })
    sourceRadio.dispatchEvent(homeKey)
    expect(homeKey.defaultPrevented).toBe(true)
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')
    expect(document.activeElement).toBe(diagramRadio)

    // Unrelated keys and modified arrow keys do not prevent default or change view.
    const unrelatedKey = new KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true })
    diagramRadio.dispatchEvent(unrelatedKey)
    expect(unrelatedKey.defaultPrevented).toBe(false)
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')

    const ctrlArrowRight = new KeyboardEvent('keydown', {
      key: 'ArrowRight',
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    })
    diagramRadio.dispatchEvent(ctrlArrowRight)
    expect(ctrlArrowRight.defaultPrevented).toBe(false)
    expect(flowCard.dataset.lmMermaidState).toBe('diagram')

    // Copy via navigator.clipboard.writeText on uncopied seqCard copy button.
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const seqCopyBtn = seqCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
    expect(seqCopyBtn.classList.contains('is-copied')).toBe(false)
    seqCopyBtn.click()
    await flushMicrotasks()
    expect(writeText).toHaveBeenCalledWith(seqSource)
    expect(seqCopyBtn.getAttribute('aria-label')).toBe('Copied')
    expect(seqCopyBtn.getAttribute('title')).toBe('Copied')
    expect(seqCopyBtn.classList.contains('is-copied')).toBe(true)
    expect(seqCopyBtn.innerHTML).toBe(parseNormalizedHtml(MERMAID_CARD_ICONS.check))

    // Copy fallback via <textarea> when clipboard rejects on uncopied flowCard copy button.
    expect(copyBtn.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn.classList.contains('is-copied')).toBe(false)
    let capturedTextareaValue: string | null = null
    const execCommand = vi.fn(() => {
      const ta = document.querySelector<HTMLTextAreaElement>('textarea')
      capturedTextareaValue = ta?.value ?? null
      return true
    })
    ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = execCommand
    writeText.mockRejectedValueOnce(new Error('denied'))
    copyBtn.click()
    await flushMicrotasks()
    expect(writeText).toHaveBeenCalledWith(flowSource)
    expect(execCommand).toHaveBeenCalledWith('copy')
    expect(capturedTextareaValue).toBe(flowSource)
    expect(document.querySelector('textarea')).toBeNull()
    expect(copyBtn.getAttribute('aria-label')).toBe('Copied')
    expect(copyBtn.getAttribute('title')).toBe('Copied')
    expect(copyBtn.classList.contains('is-copied')).toBe(true)
    expect(copyBtn.innerHTML).toBe(parseNormalizedHtml(MERMAID_CARD_ICONS.check))

    // Download from Diagram view and Source view.
    const dlSpy = spyOnBlobDownloads('blob:dl-')

    downloadBtn.click()
    expect(dlSpy.blobs).toHaveLength(1)

    sourceRadio.click()
    downloadBtn.click()
    expect(dlSpy.blobs).toHaveLength(2)

    for (let i = 0; i < 2; i++) {
      const exportedSvg = await dlSpy.blobs[i]!.text()
      expect(dlSpy.clicked[i]!.download).toBe('diagram.svg')
      expect(exportedSvg).toContain('<svg')
      expect((exportedSvg.match(/xmlns="http:\/\/www\.w3\.org\/2000\/svg"/g) ?? []).length).toBe(1)
      expect(exportedSvg).toContain('<rect ')
      expect(exportedSvg).not.toContain('var(--pele-')
    }
  })

  it('handles invalid syntax and empty source by showing error banner, disabling Diagram radio, and keeping Source active', async () => {
    document.body.innerHTML = buildCardHtml('not-a-valid-diagram %%%') + buildCardHtml('   \n  ')

    const cleanup = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup)
    await flushMicrotasks()

    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    expect(cards).toHaveLength(2)

    const [invalidCard, emptyCard] = cards as [HTMLElement, HTMLElement]
    const invalidErrorText = invalidCard.querySelector<HTMLElement>('[data-lm-mermaid-error]')!.textContent ?? ''
    const emptyErrorText = emptyCard.querySelector<HTMLElement>('[data-lm-mermaid-error]')!.textContent ?? ''
    expect(emptyErrorText).toBe('Could not render diagram: Mermaid source is empty.')
    expect(invalidErrorText.startsWith('Could not render diagram: ')).toBe(true)
    expect(invalidErrorText).not.toBe(emptyErrorText)
    expect(invalidErrorText.slice('Could not render diagram: '.length).trim().length).toBeGreaterThan(0)

    for (const card of cards) {
      expect(card.dataset.lmMermaidState).toBe('error')
      const errorEl = card.querySelector<HTMLElement>('[data-lm-mermaid-error]')!
      const diagramRadio = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="diagram"]')!
      const sourceRadio = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!
      const downloadBtn = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-download]')!
      const expandBtn = card.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!

      expect(errorEl.hidden).toBe(false)
      expect(errorEl.getAttribute('role')).toBe('alert')
      expect(diagramRadio.getAttribute('aria-disabled')).toBe('true')
      expect(diagramRadio.getAttribute('aria-checked')).toBe('false')
      expect(diagramRadio.tabIndex).toBe(-1)
      expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
      expect(sourceRadio.tabIndex).toBe(0)
      expect(downloadBtn.hidden).toBe(true)
      expect(expandBtn.hidden).toBe(true)

      // Click and arrow-key attempts to switch back to Diagram are rejected.
      diagramRadio.click()
      expect(card.dataset.lmMermaidState).toBe('error')
      expect(diagramRadio.getAttribute('aria-checked')).toBe('false')

      const arrowLeft = new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true })
      sourceRadio.dispatchEvent(arrowLeft)
      expect(arrowLeft.defaultPrevented).toBe(true)
      expect(card.dataset.lmMermaidState).toBe('error')
      expect(sourceRadio.getAttribute('aria-checked')).toBe('true')
      expect(diagramRadio.getAttribute('aria-checked')).toBe('false')
      expect(document.activeElement).toBe(sourceRadio)

      const ctrlArrowLeft = new KeyboardEvent('keydown', {
        key: 'ArrowLeft',
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      })
      sourceRadio.dispatchEvent(ctrlArrowLeft)
      expect(ctrlArrowLeft.defaultPrevented).toBe(false)

      const unrelated = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
      sourceRadio.dispatchEvent(unrelated)
      expect(unrelated.defaultPrevented).toBe(false)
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
      const dlSpy = spyOnBlobDownloads('blob:dialog-')
      dialogDownloadBtn.click()
      expect(dlSpy.blobs).toHaveLength(1)
      expect(dlSpy.clicked[0]!.download).toBe('diagram.svg')
      const dialogExport = await dlSpy.blobs[0]!.text()
      expect(dialogExport).toContain('<svg')
      expect(dialogExport).toContain('<rect ')
      expect(dialogExport).toContain('Docs')
      expect(dialogExport).toContain('External')
      expect(dialogExport).not.toContain('var(--pele-')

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
      const labelBeforeKeyZoom = labelEl.textContent
      const openKeyZoom = new KeyboardEvent('keydown', { key: '+', bubbles: true, cancelable: true })
      dialog.dispatchEvent(openKeyZoom)
      expect(openKeyZoom.defaultPrevented).toBe(true)
      expect(labelEl.textContent).not.toBe(labelBeforeKeyZoom)
      expect(labelEl.textContent).toMatch(/^\d+%$/)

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

  it('ignores async dialog Copy settlement after switching cards, restores focus after textarea fallback, supports re-init after cleanup, preserves modified arrow keys with radio wrapping, triggers document.fonts.load, and sets horizontal-scroll min-width floor for wide diagrams', async () => {
    const polyfill = installDialogPolyfill()
    const originalFonts = Object.getOwnPropertyDescriptor(document, 'fonts')
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    const originalExecCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
    try {
      // 1. TRAPS-11: defaultWaitForFonts calls document.fonts.load for computed font stacks
      // and waits for fonts.load to settle even when document.fonts.ready is already resolved.
      const loadCalls: string[] = []
      const fontLoadDeferred = deferred<unknown[]>()
      const fontsStub = {
        load: vi.fn((fontSpec: string) => {
          loadCalls.push(fontSpec)
          return fontLoadDeferred.promise
        }),
        ready: Promise.resolve(),
      }
      Object.defineProperty(document, 'fonts', { configurable: true, value: fontsStub })
      document.documentElement.style.setProperty('--hx-font-mono', '"Hack", monospace')

      const wideSource = [
        'flowchart LR',
        '  A["Very wide architecture stage one"] --> B["Stage two processing"] --> C["Stage three verification"] --> D["Stage four deployment"] --> E["Stage five telemetry"]',
      ].join('\n')
      const narrowSource = 'flowchart TD\n  X --> Y'
      document.body.innerHTML = buildCardHtml(wideSource) + buildCardHtml(narrowSource)

      const cleanup1 = initSiteMermaidCards(document)
      cleanups.push(cleanup1)
      await flushMicrotasks()
      expect(loadCalls.some(spec => spec.includes('Hack'))).toBe(true)
      expect(document.querySelector('[data-lm-mermaid-stage] svg')).toBeNull()

      fontLoadDeferred.resolve([])
      await flushMicrotasks()

      const [wideCard, narrowCard] = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]')) as [HTMLElement, HTMLElement]
      const wideStage = wideCard.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!
      const narrowStage = narrowCard.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!
      expect(wideStage.querySelector('svg')).not.toBeNull()
      expect(narrowStage.querySelector('svg')).not.toBeNull()

      // 2. REMOVALS-1: wide diagram (>540px) sets --lm-mermaid-min-w to min(round(w * 0.72), 640)px; narrow diagram does not.
      const wideRenderResult = renderSpy.mock.results[0]?.value as RenderResult | undefined
      expect(wideRenderResult).toBeDefined()
      expect(wideRenderResult!.width).toBeGreaterThan(540)
      const expectedMinWidth = Math.min(Math.round(wideRenderResult!.width * 0.72), 640)
      expect(wideStage.style.getPropertyValue('--lm-mermaid-min-w')).toBe(`${expectedMinWidth}px`)
      expect(narrowStage.style.getPropertyValue('--lm-mermaid-min-w')).toBe('')

      // 3. SWEEP-1: modified arrow keys are not intercepted, and unmodified arrow keys wrap around.
      const diagramRadio = wideCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="diagram"]')!
      const sourceRadio = wideCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!
      const altLeft = new KeyboardEvent('keydown', {
        key: 'ArrowLeft',
        altKey: true,
        bubbles: true,
        cancelable: true,
      })
      diagramRadio.dispatchEvent(altLeft)
      expect(altLeft.defaultPrevented).toBe(false)
      expect(wideCard.dataset.lmMermaidState).toBe('diagram')

      const metaRight = new KeyboardEvent('keydown', {
        key: 'ArrowRight',
        metaKey: true,
        bubbles: true,
        cancelable: true,
      })
      diagramRadio.dispatchEvent(metaRight)
      expect(metaRight.defaultPrevented).toBe(false)
      expect(wideCard.dataset.lmMermaidState).toBe('diagram')

      // Wrapping: ArrowLeft from diagram wraps to source; ArrowRight from source wraps to diagram.
      diagramRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true }))
      expect(wideCard.dataset.lmMermaidState).toBe('source')
      sourceRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }))
      expect(wideCard.dataset.lmMermaidState).toBe('diagram')

      // 4. SCAN-4: fallback textarea copy restores keyboard focus to the Copy button even when another control held focus.
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
      ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = vi.fn(() => true)
      const copyBtn = wideCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
      diagramRadio.focus()
      expect(document.activeElement).toBe(diagramRadio)
      copyBtn.click()
      expect(document.activeElement).toBe(copyBtn)

      // 5. SCAN-2: pending dialog Copy promise from Card 1 must not mark Card 2 "Copied" or run fallback after switch.
      let resolveCopy1!: () => void
      let rejectCopy1!: (err: Error) => void
      const writeText = vi.fn()
        .mockImplementationOnce(() => new Promise<void>((resolve) => { resolveCopy1 = resolve }))
        .mockImplementationOnce(() => new Promise<void>((_, reject) => { rejectCopy1 = reject }))
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: { writeText },
      })

      const expand1 = wideCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
      const expand2 = narrowCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
      expand1.click()
      const dialog = document.querySelector<HTMLDialogElement>('dialog.lm-panzoom-dialog')!
      const dialogCopyBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-copy]')!
      const closeBtn = dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-close]')!

      dialogCopyBtn.click()
      closeBtn.click()
      expand2.click()
      resolveCopy1()
      await flushMicrotasks()
      expect(dialogCopyBtn.getAttribute('aria-label')).toBe('Copy source')
      expect(dialogCopyBtn.classList.contains('is-copied')).toBe(false)

      // Same check when Card 2's copy rejects after switching back to Card 1: fallback must not run.
      const execSpy = vi.fn(() => true)
      ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = execSpy
      dialogCopyBtn.click()
      closeBtn.click()
      expand1.click()
      rejectCopy1(new Error('denied'))
      await flushMicrotasks()
      expect(execSpy).not.toHaveBeenCalled()
      expect(dialogCopyBtn.getAttribute('aria-label')).toBe('Copy source')
      closeBtn.click()

      // 6. SCAN-3: cleanup removes data-lm-mermaid-bound, destroys the dialog, and leaves controls inert until re-init.
      cleanup1()
      expect(wideCard.hasAttribute('data-lm-mermaid-bound')).toBe(false)
      expect(document.querySelector('dialog.lm-panzoom-dialog')).toBeNull()

      writeText.mockClear()
      execSpy.mockClear()
      sourceRadio.click()
      expect(wideCard.dataset.lmMermaidState).toBe('diagram')
      expand1.click()
      expect(document.querySelector('dialog.lm-panzoom-dialog')).toBeNull()
      copyBtn.click()
      expect(writeText).not.toHaveBeenCalled()
      expect(execSpy).not.toHaveBeenCalled()
      expect(copyBtn.classList.contains('is-copied')).toBe(false)

      const cleanup2 = initSiteMermaidCards(document, {
        waitForFonts: () => Promise.resolve(),
      })
      cleanups.push(cleanup2)
      await flushMicrotasks()
      sourceRadio.click()
      expect(wideCard.dataset.lmMermaidState).toBe('source')
    }
    finally {
      document.documentElement.style.removeProperty('--hx-font-mono')
      if (originalFonts)
        Object.defineProperty(document, 'fonts', originalFonts)
      else
        delete (document as unknown as Record<string, unknown>).fonts
      if (originalClipboard)
        Object.defineProperty(navigator, 'clipboard', originalClipboard)
      else
        delete (navigator as unknown as Record<string, unknown>).clipboard
      if (originalExecCommand)
        Object.defineProperty(document, 'execCommand', originalExecCommand)
      else
        delete (document as unknown as Record<string, unknown>).execCommand
      polyfill.restore()
    }
  })

  it('deduplicates identical Mermaid sources through renderCache while keeping card controls independent', async () => {
    const polyfill = installDialogPolyfill()
    try {
      const dupSource = 'flowchart LR\n  Alpha["Alpha"] --> Beta["Beta"]'
      const distinctSource = 'flowchart TD\n  Gamma["Gamma"] --> Delta["Delta"]'
      document.body.innerHTML = buildCardHtml(dupSource) + buildCardHtml(dupSource) + buildCardHtml(distinctSource)

      renderSpy.mockClear()
      const cleanup = initSiteMermaidCards(document, {
        waitForFonts: () => Promise.resolve(),
      })
      cleanups.push(cleanup)
      await flushMicrotasks()

      expect(renderSpy).toHaveBeenCalledTimes(2)

      const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
      expect(cards).toHaveLength(3)
      const [card1, card2, card3] = cards as [HTMLElement, HTMLElement, HTMLElement]

      const stage1 = card1.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!
      const stage2 = card2.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!
      const stage3 = card3.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!
      expect(stage1.querySelector('svg')).not.toBeNull()
      expect(stage1.innerHTML).toBe(stage2.innerHTML)
      expect(stage3.innerHTML).not.toBe(stage1.innerHTML)

      // View toggles are independent across duplicate cards.
      card1.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!.click()
      expect(card1.dataset.lmMermaidState).toBe('source')
      expect(card2.dataset.lmMermaidState).toBe('diagram')

      // Copy state is independent across duplicate cards.
      const writeText = vi.fn().mockResolvedValue(undefined)
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: { writeText },
      })
      const copy1 = card1.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
      const copy2 = card2.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
      copy1.click()
      await flushMicrotasks()
      expect(copy1.classList.contains('is-copied')).toBe(true)
      expect(copy2.classList.contains('is-copied')).toBe(false)
      expect(copy2.getAttribute('aria-label')).toBe('Copy source')

      // Expand focus restoration tracks each duplicate card's own trigger button.
      const expand1 = card1.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
      const expand2 = card2.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
      expand1.click()
      const dialog = document.querySelector<HTMLDialogElement>('dialog.lm-panzoom-dialog')!
      dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-close]')!.click()
      expect(document.activeElement).toBe(expand1)

      expand2.click()
      dialog.querySelector<HTMLButtonElement>('[data-lm-panzoom-close]')!.click()
      expect(document.activeElement).toBe(expand2)
    }
    finally {
      polyfill.restore()
    }
  })

  it('computes --lm-mermaid-min-w across the 540px threshold, 640px cap, and error-state clearing', async () => {
    const cases: Array<{ source: string, width?: number, shouldThrow?: boolean, expectedMinW: string }> = [
      { source: 'flowchart LR\n  W540 --> End', width: 540, expectedMinW: '' },
      { source: 'flowchart LR\n  W541 --> End', width: 541, expectedMinW: `${Math.round(541 * 0.72)}px` },
      { source: 'flowchart LR\n  W700 --> End', width: 700, expectedMinW: `${Math.round(700 * 0.72)}px` },
      { source: 'flowchart LR\n  W888 --> End', width: 888, expectedMinW: `${Math.round(888 * 0.72)}px` },
      { source: 'flowchart LR\n  W889 --> End', width: 889, expectedMinW: '640px' },
      { source: 'flowchart LR\n  W1400 --> End', width: 1400, expectedMinW: '640px' },
      { source: 'flowchart LR\n  Err --> End', shouldThrow: true, expectedMinW: '' },
    ]

    document.body.innerHTML = cases.map(item => buildCardHtml(item.source)).join('')
    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    // Pre-seed stale --lm-mermaid-min-w on every card so we prove both <=540 and error cards clear it.
    for (const card of cards)
      card.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!.style.setProperty('--lm-mermaid-min-w', '555px')

    let callIndex = 0
    renderSpy.mockImplementation(() => {
      const spec = cases[callIndex++]!
      if (spec.shouldThrow)
        throw new Error('forced render error')
      return makeFakeRenderResult(spec.width!)
    })

    const cleanup = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup)
    await flushMicrotasks()

    for (let i = 0; i < cases.length; i++) {
      const stage = cards[i]!.querySelector<HTMLElement>('[data-lm-mermaid-stage]')!
      expect(stage.style.getPropertyValue('--lm-mermaid-min-w')).toBe(cases[i]!.expectedMinW)
    }
    expect(cards[cases.length - 1]!.dataset.lmMermaidState).toBe('error')
  })

  it('expires inline Copy feedback after 1800ms and resets the timer on rapid repeat clicks', async () => {
    vi.useFakeTimers()
    document.body.innerHTML = buildCardHtml('flowchart LR\n  CopyTimer --> Done')

    const cleanup = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup)
    await flushMicrotasks()

    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })

    const copyBtn = document.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
    copyBtn.click()
    await flushMicrotasks()
    expect(copyBtn.getAttribute('aria-label')).toBe('Copied')
    expect(copyBtn.getAttribute('title')).toBe('Copied')
    expect(copyBtn.classList.contains('is-copied')).toBe(true)
    expect(copyBtn.innerHTML).toBe(parseNormalizedHtml(MERMAID_CARD_ICONS.check))

    // Advance 1000ms and click again; the second click must restart the 1800ms window.
    vi.advanceTimersByTime(1000)
    expect(copyBtn.getAttribute('aria-label')).toBe('Copied')

    copyBtn.click()
    await flushMicrotasks()
    vi.advanceTimersByTime(1000)
    expect(copyBtn.getAttribute('aria-label')).toBe('Copied')
    expect(copyBtn.classList.contains('is-copied')).toBe(true)

    // 1800ms after the second click resets label, title, class, and icon.
    vi.advanceTimersByTime(800)
    expect(copyBtn.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn.getAttribute('title')).toBe('Copy source')
    expect(copyBtn.classList.contains('is-copied')).toBe(false)
    expect(copyBtn.innerHTML).toBe(parseNormalizedHtml(MERMAID_CARD_ICONS.copy))
  })

  it('handles inline Copy failures, post-dispose async settlements, and cleanup reset while copied', async () => {
    vi.useFakeTimers()

    // 1. Missing clipboard + execCommand returning false leaves button uncopied.
    document.body.innerHTML = buildCardHtml('flowchart LR\n  FailA --> FailB')
    const cleanup1 = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup1)
    await flushMicrotasks()

    const copyBtn1 = document.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = vi.fn(() => false)
    copyBtn1.click()
    expect(copyBtn1.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn1.classList.contains('is-copied')).toBe(false)

    // 2. Rejected clipboard + absent execCommand leaves button uncopied.
    delete (document as unknown as Record<string, unknown>).execCommand
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: vi.fn().mockRejectedValue(new Error('denied')),
      },
    })
    copyBtn1.click()
    await flushMicrotasks()
    expect(copyBtn1.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn1.classList.contains('is-copied')).toBe(false)

    // 3. Unresolved writeText resolving AFTER cleanup leaves button uncopied.
    const resolveAfterDispose = deferred<void>()
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: vi.fn(() => resolveAfterDispose.promise),
      },
    })
    copyBtn1.click()
    cleanup1()
    resolveAfterDispose.resolve()
    await flushMicrotasks()
    expect(copyBtn1.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn1.classList.contains('is-copied')).toBe(false)

    // 4. Unresolved writeText rejecting AFTER cleanup neither runs execCommand nor marks copied.
    const cleanup2 = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup2)
    await flushMicrotasks()

    const rejectAfterDispose = deferred<void>()
    const execSpy = vi.fn(() => true)
    ;(document as Document & { execCommand?: (cmd: string) => boolean }).execCommand = execSpy
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: vi.fn(() => rejectAfterDispose.promise),
      },
    })
    copyBtn1.click()
    cleanup2()
    rejectAfterDispose.reject(new Error('late failure'))
    await flushMicrotasks()
    expect(execSpy).not.toHaveBeenCalled()
    expect(copyBtn1.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn1.classList.contains('is-copied')).toBe(false)

    // 5. Cleanup while currently in "Copied" state resets button immediately and cancels feedback timer.
    const cleanup3 = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanup3)
    await flushMicrotasks()
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: vi.fn().mockResolvedValue(undefined),
      },
    })
    copyBtn1.click()
    await flushMicrotasks()
    expect(copyBtn1.getAttribute('aria-label')).toBe('Copied')
    expect(copyBtn1.classList.contains('is-copied')).toBe(true)

    cleanup3()
    expect(copyBtn1.getAttribute('aria-label')).toBe('Copy source')
    expect(copyBtn1.getAttribute('title')).toBe('Copy source')
    expect(copyBtn1.classList.contains('is-copied')).toBe(false)
    expect(copyBtn1.innerHTML).toBe(parseNormalizedHtml(MERMAID_CARD_ICONS.copy))
    expect(() => vi.advanceTimersByTime(5000)).not.toThrow()
  })

  it('falls back to <code> font family when --hx-font-mono is unset and renders despite document.fonts failures or emptiness', async () => {
    const originalFonts = Object.getOwnPropertyDescriptor(document, 'fonts')
    try {
      // 1. Unset --hx-font-mono -> readComputedFontStacks falls back to the card's <code> fontFamily.
      document.documentElement.style.removeProperty('--hx-font-mono')
      document.body.innerHTML = buildCardHtml('flowchart LR\n  CodeFont --> Done')
      const codeEl = document.querySelector<HTMLElement>('code')!
      codeEl.style.fontFamily = '"JetBrains Mono", monospace'

      const loadCalls: string[] = []
      Object.defineProperty(document, 'fonts', {
        configurable: true,
        value: {
          load: vi.fn((spec: string) => {
            loadCalls.push(spec)
            return Promise.resolve([])
          }),
          ready: Promise.resolve(),
        },
      })

      const cleanupCodeFallback = initSiteMermaidCards(document)
      cleanups.push(cleanupCodeFallback)
      await flushMicrotasks()
      expect(loadCalls.some(spec => spec.includes('JetBrains Mono'))).toBe(true)
      expect(document.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
      cleanupCodeFallback()

      // 2. defaultWaitForFonts error and empty paths all still render cleanly.
      const fontStubs: Array<{ label: string, build: () => unknown }> = [
        {
          label: 'sync throw from fonts.load',
          build: () => ({
            load: () => { throw new Error('unparseable font spec') },
            ready: Promise.resolve(),
          }),
        },
        {
          label: 'rejected promise from fonts.load',
          build: () => ({
            load: () => Promise.reject(new Error('font load rejected')),
            ready: Promise.resolve(),
          }),
        },
        {
          label: 'rejected fonts.ready',
          build: () => {
            let readyPromise: Promise<unknown> | undefined
            return {
              get ready() {
                readyPromise ??= Promise.reject(new Error('fonts.ready rejected'))
                return readyPromise
              },
            }
          },
        },
        {
          label: 'empty document.fonts object',
          build: () => ({}),
        },
      ]

      for (const scenario of fontStubs) {
        document.body.innerHTML = buildCardHtml('flowchart LR\n  FontCase --> Ok')
        document.querySelector<HTMLElement>('code')!.style.fontFamily = '"Fira Code", monospace'
        Object.defineProperty(document, 'fonts', {
          configurable: true,
          value: scenario.build(),
        })
        const cleanup = initSiteMermaidCards(document)
        cleanups.push(cleanup)
        await flushMicrotasks()
        const stageSvg = document.querySelector('[data-lm-mermaid-stage] svg')
        expect(stageSvg, scenario.label).not.toBeNull()
        cleanup()
      }
    }
    finally {
      document.documentElement.style.removeProperty('--hx-font-mono')
      if (originalFonts)
        Object.defineProperty(document, 'fonts', originalFonts)
      else
        delete (document as unknown as Record<string, unknown>).fonts
    }
  })

  it('keeps pending state across Source and Diagram toggles and ignores Download or Expand clicks while pending or errored', async () => {
    const fontsDeferred = deferred<void>()
    document.body.innerHTML = buildCardHtml('flowchart LR\n  PendingA --> PendingB') + buildCardHtml('   ')

    const cleanup = initSiteMermaidCards(document, {
      waitForFonts: () => fontsDeferred.promise,
      fontTimeoutMs: 60_000,
    })
    cleanups.push(cleanup)

    const [pendingCard, emptyCard] = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]')) as [HTMLElement, HTMLElement]
    const diagramRadio = pendingCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="diagram"]')!
    const sourceRadio = pendingCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')!
    const downloadBtn = pendingCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-download]')!
    const expandBtn = pendingCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
    const dlSpy = spyOnBlobDownloads('blob:pending-guard-')

    // Pending -> Source -> Diagram returns to pending and keeps Download/Expand hidden.
    expect(pendingCard.dataset.lmMermaidState).toBe('pending')
    sourceRadio.click()
    expect(pendingCard.dataset.lmMermaidState).toBe('source')
    expect(downloadBtn.hidden).toBe(true)
    expect(expandBtn.hidden).toBe(true)

    diagramRadio.click()
    expect(pendingCard.dataset.lmMermaidState).toBe('pending')
    expect(downloadBtn.hidden).toBe(true)
    expect(expandBtn.hidden).toBe(true)

    // Programmatic clicks on hidden Download/Expand while pending do nothing.
    downloadBtn.click()
    expandBtn.click()
    expect(dlSpy.blobs).toHaveLength(0)
    expect(document.querySelector('dialog.lm-panzoom-dialog')).toBeNull()

    // Resolve fonts so emptyCard transitions to error; programmatic Download/Expand still do nothing.
    fontsDeferred.resolve()
    await flushMicrotasks()
    expect(pendingCard.dataset.lmMermaidState).toBe('diagram')
    expect(emptyCard.dataset.lmMermaidState).toBe('error')

    const errorDownloadBtn = emptyCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-download]')!
    const errorExpandBtn = emptyCard.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
    expect(errorDownloadBtn.hidden).toBe(true)
    expect(errorExpandBtn.hidden).toBe(true)
    errorDownloadBtn.click()
    errorExpandBtn.click()
    expect(dlSpy.blobs).toHaveLength(0)
    expect(document.querySelector('dialog.lm-panzoom-dialog')).toBeNull()
  })

  it('binds only the passed card element root and skips malformed cards without blocking valid siblings', async () => {
    // 1. Single <figure> root binds only that card and leaves siblings untouched.
    document.body.innerHTML = buildCardHtml('flowchart LR\n  Root1 --> End') + buildCardHtml('flowchart LR\n  Sibling2 --> End')
    const [card1, card2] = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]')) as [HTMLElement, HTMLElement]

    const cleanupSingle = initSiteMermaidCards(card1, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanupSingle)
    await flushMicrotasks()

    expect(card1.hasAttribute('data-lm-mermaid-bound')).toBe(true)
    expect(card1.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
    expect(card2.hasAttribute('data-lm-mermaid-bound')).toBe(false)
    expect(card2.querySelector('[data-lm-mermaid-stage] svg')).toBeNull()
    cleanupSingle()

    // 2. Malformed card missing [data-lm-mermaid-stage] is skipped without blocking a valid sibling.
    const malformedHtml = buildCardHtml('flowchart LR\n  Broken --> Card')
      .replace('<div class="lm-mermaid-stage" data-lm-mermaid-stage data-pagefind-ignore></div>', '')
    document.body.innerHTML = malformedHtml + buildCardHtml('flowchart LR\n  Valid --> Sibling')
    const [malformedCard, validCard] = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]')) as [HTMLElement, HTMLElement]

    const cleanupMixed = initSiteMermaidCards(document, {
      waitForFonts: () => Promise.resolve(),
    })
    cleanups.push(cleanupMixed)
    await flushMicrotasks()

    expect(malformedCard.hasAttribute('data-lm-mermaid-bound')).toBe(false)
    expect(validCard.hasAttribute('data-lm-mermaid-bound')).toBe(true)
    expect(validCard.dataset.lmMermaidState).toBe('diagram')
    expect(validCard.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()
  })

  it('cancels pending renders on cleanup across font resolve, timeout, and beforeprint, and treats repeated cleanup after dialog open as idempotent', async () => {
    vi.useFakeTimers()

    // 1. Disposing while pending prevents render on waitForFonts resolve, fontTimeoutMs, and beforeprint.
    const fontsDeferred = deferred<void>()
    document.body.innerHTML = buildCardHtml('flowchart LR\n  PendingDispose --> End')
    const cleanupPending = initSiteMermaidCards(document, {
      waitForFonts: () => fontsDeferred.promise,
      fontTimeoutMs: 1500,
    })
    cleanups.push(cleanupPending)

    cleanupPending()
    fontsDeferred.resolve()
    await flushMicrotasks()
    vi.advanceTimersByTime(5000)
    window.dispatchEvent(new Event('beforeprint'))

    const pendingCard = document.querySelector<HTMLElement>('[data-lm-mermaid-card]')!
    expect(pendingCard.hasAttribute('data-lm-mermaid-bound')).toBe(false)
    expect(pendingCard.querySelector('[data-lm-mermaid-stage] svg')).toBeNull()

    // 2. Calling cleanup twice after opening the shared dialog is idempotent.
    vi.useRealTimers()
    const polyfill = installDialogPolyfill()
    try {
      document.body.innerHTML = buildCardHtml('flowchart LR\n  Idempotent --> Close')
      const cleanupOpen = initSiteMermaidCards(document, {
        waitForFonts: () => Promise.resolve(),
      })
      cleanups.push(cleanupOpen)
      await flushMicrotasks()

      const expandBtn = document.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')!
      expandBtn.click()
      expect(document.querySelector('dialog.lm-panzoom-dialog')).not.toBeNull()

      cleanupOpen()
      expect(document.querySelector('dialog.lm-panzoom-dialog')).toBeNull()
      expect(document.querySelector('[data-lm-mermaid-card]')?.hasAttribute('data-lm-mermaid-bound')).toBe(false)
      expect(() => cleanupOpen()).not.toThrow()
      expect(document.querySelector('dialog.lm-panzoom-dialog')).toBeNull()
    }
    finally {
      polyfill.restore()
    }
  })

  it('boots immediately when readyState is not loading and avoids duplicate listeners on repeat boot calls', async () => {
    document.body.innerHTML = buildCardHtml('flowchart LR\n  ImmediateBoot --> Ready')
    const originalReadyState = Object.getOwnPropertyDescriptor(document, 'readyState')
    Object.defineProperty(document, 'readyState', {
      configurable: true,
      get: () => 'complete',
    })
    const addEventListenerSpy = vi.spyOn(document, 'addEventListener')
    try {
      bootSiteMermaidCards()
      bootSiteMermaidCards()

      const domContentLoadedCalls = addEventListenerSpy.mock.calls.filter(([type]) => type === 'DOMContentLoaded')
      expect(domContentLoadedCalls).toHaveLength(0)

      const card = document.querySelector<HTMLElement>('[data-lm-mermaid-card]')!
      expect(card.hasAttribute('data-lm-mermaid-bound')).toBe(true)

      await flushMicrotasks()
      expect(card.dataset.lmMermaidState).toBe('diagram')
      expect(card.querySelector('[data-lm-mermaid-stage] svg')).not.toBeNull()

      const writeText = vi.fn().mockResolvedValue(undefined)
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: { writeText },
      })
      card.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')!.click()
      await flushMicrotasks()
      expect(writeText).toHaveBeenCalledTimes(1)
    }
    finally {
      if (originalReadyState)
        Object.defineProperty(document, 'readyState', originalReadyState)
      else
        delete (document as unknown as Record<string, unknown>).readyState
    }
  })
})
