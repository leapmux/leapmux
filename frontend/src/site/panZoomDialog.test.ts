// @vitest-environment jsdom
import type { PanZoomDialogCopyControl, PanZoomDialogOpenInput, SharedDialogHandles } from './panZoomDialog'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PANZOOM_EXCLUDE_CLASS } from '~/components/common/panZoomController'
import { spyOnBlobDownloads } from '~/test-support/blobDownload'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { MERMAID_CARD_ICONS } from './mermaidIcons'
import { createPanZoomDialog } from './panZoomDialog'

const SAMPLE_SVG = [
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 200" width="400" height="200">',
  '  <rect x="10" y="10" width="120" height="40" fill="var(--pele-node-bg, #eeeeee)"/>',
  '  <text x="20" y="35">Alpha Node</text>',
  '</svg>',
].join('')

function parseNormalizedHtml(markup: string): string {
  const host = document.createElement('div')
  host.innerHTML = markup
  return host.innerHTML
}

function stubDialogRects(dialog: HTMLDialogElement, width: number, height: number): void {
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

interface DialogElements {
  dialogEl: HTMLDialogElement
  titleEl: HTMLElement
  closeBtn: HTMLButtonElement
  viewportEl: HTMLElement
  toolbarEl: HTMLElement
  zoomOutBtn: HTMLButtonElement
  labelEl: HTMLElement
  zoomInBtn: HTMLButtonElement
  fitBtn: HTMLButtonElement
  actualBtn: HTMLButtonElement
  dividerEl: HTMLElement
  copyBtn: HTMLButtonElement
  downloadBtn: HTMLButtonElement
  stageEl: HTMLElement
  surfaceEl: HTMLElement
}

function queryDialogElements(): DialogElements {
  const dialogEl = document.querySelector<HTMLDialogElement>('dialog.lm-panzoom-dialog')!
  return {
    dialogEl,
    titleEl: dialogEl.querySelector<HTMLElement>('.lm-panzoom-dialog-title')!,
    closeBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-close]')!,
    viewportEl: dialogEl.querySelector<HTMLElement>('[data-lm-panzoom-viewport]')!,
    toolbarEl: dialogEl.querySelector<HTMLElement>('.lm-panzoom-toolbar')!,
    zoomOutBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-out]')!,
    labelEl: dialogEl.querySelector<HTMLElement>('[data-lm-panzoom-label]')!,
    zoomInBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-in]')!,
    fitBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-fit]')!,
    actualBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-actual]')!,
    dividerEl: dialogEl.querySelector<HTMLElement>('.lm-panzoom-divider')!,
    copyBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-copy]')!,
    downloadBtn: dialogEl.querySelector<HTMLButtonElement>('[data-lm-panzoom-download]')!,
    stageEl: dialogEl.querySelector<HTMLElement>('[data-lm-panzoom-stage]')!,
    surfaceEl: dialogEl.querySelector<HTMLElement>('[data-lm-panzoom-surface]')!,
  }
}

function createCardFixture(label = 'Expand'): {
  cardEl: HTMLElement
  triggerButton: HTMLButtonElement
} {
  const cardEl = document.createElement('figure')
  const triggerButton = document.createElement('button')
  triggerButton.type = 'button'
  triggerButton.textContent = label
  cardEl.appendChild(triggerButton)
  document.body.appendChild(cardEl)
  return { cardEl, triggerButton }
}

interface MockCopyControl extends PanZoomDialogCopyControl {
  copyCalls: Array<{ text: string, isStale: () => boolean }>
  resetCount: number
}

function createMockCopyControl(): MockCopyControl {
  const control: MockCopyControl = {
    copyCalls: [],
    resetCount: 0,
    copy(text, isStale) {
      control.copyCalls.push({ text, isStale })
    },
    reset() {
      control.resetCount++
    },
  }
  return control
}

describe('createPanZoomDialog', () => {
  let originalShowModal: typeof HTMLDialogElement.prototype.showModal
  let originalClose: typeof HTMLDialogElement.prototype.close
  let originalResizeObserver: typeof globalThis.ResizeObserver
  let handlesToDestroy: SharedDialogHandles[] = []
  let showModalSpy: ReturnType<typeof vi.fn<(this: HTMLDialogElement) => void>>
  let closeSpy: ReturnType<typeof vi.fn<(this: HTMLDialogElement) => void>>

  beforeEach(() => {
    handlesToDestroy = []
    document.body.innerHTML = ''
    originalShowModal = HTMLDialogElement.prototype.showModal
    originalClose = HTMLDialogElement.prototype.close
    originalResizeObserver = globalThis.ResizeObserver

    showModalSpy = vi.fn(function showModal(this: HTMLDialogElement) {
      if (this.open)
        throw new DOMException('Dialog is already open', 'InvalidStateError')
      this.setAttribute('open', '')
      stubDialogRects(this, 800, 600)
    })
    closeSpy = vi.fn(function close(this: HTMLDialogElement) {
      this.removeAttribute('open')
      stubDialogRects(this, 0, 0)
      this.dispatchEvent(new Event('close'))
    })

    HTMLDialogElement.prototype.showModal = showModalSpy
    HTMLDialogElement.prototype.close = closeSpy
  })

  afterEach(() => {
    for (const handles of handlesToDestroy)
      handles.destroy()
    HTMLDialogElement.prototype.showModal = originalShowModal
    HTMLDialogElement.prototype.close = originalClose
    globalThis.ResizeObserver = originalResizeObserver
    document.body.innerHTML = ''
    vi.restoreAllMocks()
  })

  function mountDialog(opts?: { isDisposed?: () => boolean }) {
    const copyControl = createMockCopyControl()
    let boundCopyButton: HTMLButtonElement | null = null
    const createCopyControl = vi.fn((btn: HTMLButtonElement) => {
      boundCopyButton = btn
      return copyControl
    })
    const handles = createPanZoomDialog({
      isDisposed: opts?.isDisposed ?? (() => false),
      createCopyControl,
    })
    handlesToDestroy.push(handles)
    const els = queryDialogElements()
    return {
      handles,
      els,
      copyControl,
      createCopyControl,
      getBoundCopyButton: () => boundCopyButton,
    }
  }

  function makeOpenInput(overrides?: Partial<PanZoomDialogOpenInput>): PanZoomDialogOpenInput {
    const fixture = createCardFixture()
    return {
      cardEl: fixture.cardEl,
      triggerButton: fixture.triggerButton,
      source: 'flowchart LR\n  A --> B',
      svgMarkup: SAMPLE_SVG,
      naturalSize: { w: 400, h: 200 },
      ...overrides,
    }
  }

  it('renders the dialog DOM, ARIA contract, and all seven toolbar buttons with matching icons', () => {
    const { els, createCopyControl, getBoundCopyButton } = mountDialog()

    expect(els.dialogEl.parentElement).toBe(document.body)
    expect(els.dialogEl.getAttribute('aria-label')).toBe('Mermaid diagram')
    expect(els.titleEl.textContent).toBe('Mermaid diagram')
    expect(els.viewportEl.tabIndex).toBe(0)
    expect(els.toolbarEl.getAttribute('role')).toBe('toolbar')
    expect(els.toolbarEl.getAttribute('aria-label')).toBe('Zoom controls')
    expect(els.toolbarEl.classList.contains(PANZOOM_EXCLUDE_CLASS)).toBe(true)
    expect(els.dividerEl.getAttribute('aria-hidden')).toBe('true')
    expect(els.labelEl.textContent).toBe('Fit')
    expect(createCopyControl).toHaveBeenCalledTimes(1)
    expect(getBoundCopyButton()).toBe(els.copyBtn)

    const buttonSpecs: Array<{
      button: HTMLButtonElement
      label: string
      expectedHtml: string
    }> = [
      {
        button: els.closeBtn,
        label: 'Close',
        expectedHtml: parseNormalizedHtml(MERMAID_CARD_ICONS.close),
      },
      {
        button: els.zoomOutBtn,
        label: 'Zoom Out',
        expectedHtml: parseNormalizedHtml(MERMAID_CARD_ICONS.zoomOut),
      },
      {
        button: els.zoomInBtn,
        label: 'Zoom In',
        expectedHtml: parseNormalizedHtml(MERMAID_CARD_ICONS.zoomIn),
      },
      {
        button: els.fitBtn,
        label: 'Fit to View',
        expectedHtml: parseNormalizedHtml(MERMAID_CARD_ICONS.fit),
      },
      { button: els.actualBtn, label: 'Actual Size (100%)', expectedHtml: '100%' },
      {
        button: els.copyBtn,
        label: 'Copy Source',
        expectedHtml: parseNormalizedHtml(MERMAID_CARD_ICONS.copy),
      },
      {
        button: els.downloadBtn,
        label: 'Download SVG',
        expectedHtml: parseNormalizedHtml(MERMAID_CARD_ICONS.download),
      },
    ]

    for (const spec of buttonSpecs) {
      expect(spec.button.type).toBe('button')
      expect(spec.button.getAttribute('aria-label')).toBe(spec.label)
      expect(spec.button.getAttribute('title')).toBe(spec.label)
      expect(spec.button.innerHTML).toBe(spec.expectedHtml)
    }
  })

  it('ignores toolbar, close, and stage clicks before open and after close', () => {
    const { handles, els, copyControl } = mountDialog()
    const dlSpy = spyOnBlobDownloads('blob:panzoom-guard-')

    const clickAllInactiveControls = () => {
      els.zoomOutBtn.click()
      els.zoomInBtn.click()
      els.fitBtn.click()
      els.actualBtn.click()
      els.copyBtn.click()
      els.downloadBtn.click()
      els.closeBtn.click()
      els.stageEl.click()
    }

    // Before first open.
    expect(clickAllInactiveControls).not.toThrow()
    expect(copyControl.copyCalls).toHaveLength(0)
    expect(dlSpy.blobs).toHaveLength(0)
    expect(els.dialogEl.open).toBe(false)

    // Open then close, then click everything again.
    handles.open(makeOpenInput())
    expect(els.dialogEl.open).toBe(true)
    els.closeBtn.click()
    expect(els.dialogEl.open).toBe(false)

    expect(clickAllInactiveControls).not.toThrow()
    expect(copyControl.copyCalls).toHaveLength(0)
    expect(dlSpy.blobs).toHaveLength(0)
    expect(els.dialogEl.open).toBe(false)
  })

  it('skips opening when isDisposed returns true', () => {
    const { handles, els } = mountDialog({
      isDisposed: () => true,
    })

    handles.open(makeOpenInput())

    expect(showModalSpy).not.toHaveBeenCalled()
    expect(els.dialogEl.open).toBe(false)
    expect(els.surfaceEl.innerHTML).toBe('')
  })

  it('recomputes Actual on a different display without a resize event', async () => {
    const { handles, els } = mountDialog()
    try {
      vi.stubGlobal('devicePixelRatio', 3)
      handles.open(makeOpenInput({
        naturalSize: { w: 2880, h: 1800 },
      }))
      els.actualBtn.click()
      await flushAnimationFrames()
      expect(parseTransform(els.surfaceEl).scale).toBeLessThan(1)
      vi.stubGlobal('devicePixelRatio', 1)
      els.actualBtn.click()
      await flushAnimationFrames()
      expect(els.labelEl.textContent).toBe('100%')
      expect(parseTransform(els.surfaceEl).scale).toBe(1)
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  it('sizes rendered SVG from naturalSize, falls back to unit zoom when naturalSize is null, and tolerates empty svgMarkup', () => {
    const { handles, els } = mountDialog()

    // Explicit naturalSize sets data-selectable-svg and inline dimensions.
    handles.open(makeOpenInput({
      naturalSize: { w: 400, h: 200 },
    }))
    const sizedSvg = els.surfaceEl.querySelector<SVGSVGElement>('svg')!
    expect(sizedSvg).not.toBeNull()
    expect(sizedSvg.getAttribute('data-selectable-svg')).toBe('')
    expect(sizedSvg.style.width).toBe('400px')
    expect(sizedSvg.style.height).toBe('200px')
    // Viewport 800x600 minus padding (44 top, 16 right/bottom/left) -> 768x540 -> 768/400 = 1.92 -> 192%.
    expect(els.labelEl.textContent).toBe('192%')

    // Null naturalSize leaves inline width/height empty, labels Fit, and steps from 1.
    handles.open(makeOpenInput({ naturalSize: null }))
    const unsizedSvg = els.surfaceEl.querySelector<SVGSVGElement>('svg')!
    expect(unsizedSvg.getAttribute('data-selectable-svg')).toBe('')
    expect(unsizedSvg.style.width).toBe('')
    expect(unsizedSvg.style.height).toBe('')
    expect(els.labelEl.textContent).toBe('Fit')

    els.zoomInBtn.click()
    expect(els.labelEl.textContent).toBe('125%')
    els.fitBtn.click()
    expect(els.labelEl.textContent).toBe('Fit')
    els.zoomOutBtn.click()
    expect(els.labelEl.textContent).toBe('75%')

    // Empty svgMarkup opens without throwing.
    expect(() => handles.open(makeOpenInput({ svgMarkup: '', naturalSize: null }))).not.toThrow()
    expect(els.dialogEl.open).toBe(true)
    expect(els.surfaceEl.querySelector('svg')).toBeNull()
    expect(els.labelEl.textContent).toBe('Fit')
  })

  it('falls back to setting the open attribute when showModal is absent', () => {
    const { handles, els } = mountDialog()
    ;(els.dialogEl as unknown as { showModal?: unknown }).showModal = undefined
    stubDialogRects(els.dialogEl, 800, 600)

    handles.open(makeOpenInput({
      naturalSize: { w: 400, h: 200 },
    }))

    expect(els.dialogEl.hasAttribute('open')).toBe(true)
    expect(els.surfaceEl.style.touchAction).toBe('none')
    expect(els.surfaceEl.style.transformOrigin).toBe('50% 50%')
    expect(els.labelEl.textContent).toBe('192%')
    els.actualBtn.click()
    expect(els.labelEl.textContent).toBe('100%')
  })

  it('upgrades a non-modal open dialog by closing before calling showModal', () => {
    const { handles, els } = mountDialog()
    const callOrder: string[] = []

    const matchesSpy = vi.spyOn(els.dialogEl, 'matches').mockImplementation(selector => selector !== ':modal')
    els.dialogEl.close = vi.fn(function close(this: HTMLDialogElement) {
      callOrder.push('close')
      this.removeAttribute('open')
      stubDialogRects(this, 0, 0)
      this.dispatchEvent(new Event('close'))
    })
    els.dialogEl.showModal = vi.fn(function showModal(this: HTMLDialogElement) {
      callOrder.push('showModal')
      this.setAttribute('open', '')
      stubDialogRects(this, 800, 600)
    })

    // Simulate a dialog already open non-modally (`dialog.show()`).
    els.dialogEl.setAttribute('open', '')
    handles.open(makeOpenInput())

    expect(matchesSpy).toHaveBeenCalledWith(':modal')
    expect(callOrder).toEqual(['close', 'showModal'])
    expect(els.dialogEl.open).toBe(true)
    expect(els.surfaceEl.style.touchAction).toBe('none')
  })

  it('reuses an already-modal open dialog without calling showModal again or restoring prior focus', () => {
    const { handles, els, copyControl } = mountDialog()
    const matchesSpy = vi.spyOn(els.dialogEl, 'matches').mockImplementation(selector => selector === ':modal')

    const firstInput = makeOpenInput({ source: 'flowchart LR\n  One --> Two' })
    const secondInput = makeOpenInput({ source: 'flowchart TD\n  Three --> Four' })
    const focusSink = document.createElement('button')
    document.body.appendChild(focusSink)
    const firstFocusSpy = vi.spyOn(firstInput.triggerButton, 'focus')

    handles.open(firstInput)
    expect(showModalSpy).toHaveBeenCalledTimes(1)
    expect(closeSpy).toHaveBeenCalledTimes(0)

    focusSink.focus()
    handles.open(secondInput)

    expect(matchesSpy).toHaveBeenCalledWith(':modal')
    expect(showModalSpy).toHaveBeenCalledTimes(1)
    expect(closeSpy).toHaveBeenCalledTimes(0)
    expect(copyControl.resetCount).toBe(1)
    expect(firstFocusSpy).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(focusSink)
    expect(els.dialogEl.open).toBe(true)

    els.copyBtn.click()
    expect(copyControl.copyCalls).toHaveLength(1)
    expect(copyControl.copyCalls[0]!.text).toBe(secondInput.source)
  })

  it('treats an already-open dialog as modal when matches(":modal") throws SyntaxError', () => {
    const { handles, els, copyControl } = mountDialog()
    const matchesSpy = vi.spyOn(els.dialogEl, 'matches').mockImplementation(() => {
      throw new SyntaxError('Unsupported selector :modal')
    })

    const firstInput = makeOpenInput({ source: 'flowchart LR\n  A --> B' })
    const secondInput = makeOpenInput({ source: 'flowchart LR\n  C --> D' })
    const firstFocusSpy = vi.spyOn(firstInput.triggerButton, 'focus')

    handles.open(firstInput)
    expect(showModalSpy).toHaveBeenCalledTimes(1)

    handles.open(secondInput)

    expect(matchesSpy).toHaveBeenCalledWith(':modal')
    expect(showModalSpy).toHaveBeenCalledTimes(1)
    expect(closeSpy).toHaveBeenCalledTimes(0)
    expect(copyControl.resetCount).toBe(1)
    expect(firstFocusSpy).not.toHaveBeenCalled()
    expect(els.dialogEl.open).toBe(true)
  })

  it('tears down active session and restores focus when closeBtn is clicked while dialog.open is already false', () => {
    const { handles, els, copyControl } = mountDialog()
    const input = makeOpenInput()

    handles.open(input)
    expect(els.surfaceEl.style.touchAction).toBe('none')

    // Simulate dialog losing its `open` attribute without firing `close`.
    els.dialogEl.removeAttribute('open')
    expect(els.dialogEl.open).toBe(false)

    els.closeBtn.click()

    expect(closeSpy).not.toHaveBeenCalled()
    expect(copyControl.resetCount).toBe(1)
    expect(els.surfaceEl.innerHTML).toBe('')
    expect(els.surfaceEl.style.touchAction).toBe('')
    expect(document.activeElement).toBe(input.triggerButton)
  })

  it('tears down cleanly without moving focus when triggerButton is detached', () => {
    const { handles, els, copyControl } = mountDialog()
    const input = makeOpenInput()
    const focusSink = document.createElement('button')
    document.body.appendChild(focusSink)

    handles.open(input)
    input.triggerButton.remove()
    expect(input.triggerButton.isConnected).toBe(false)

    const triggerFocusSpy = vi.spyOn(input.triggerButton, 'focus')
    focusSink.focus()
    els.closeBtn.click()

    expect(els.dialogEl.open).toBe(false)
    expect(els.surfaceEl.innerHTML).toBe('')
    expect(copyControl.resetCount).toBe(1)
    expect(triggerFocusSpy).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(focusSink)
  })

  it('filters SVG anchor clicks on stageEl by defaultPrevented, modifiers, button, target, and href policy', () => {
    const { handles, els } = mountDialog()
    const linkedSvg = [
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 200" width="400" height="200">',
      '  <rect class="plain-shape" x="0" y="0" width="40" height="40"/>',
      '  <a class="site-link" href="/docs/page/"><text class="site-link-text" x="10" y="20">Docs</text></a>',
      '  <a class="ext-link" href="https://example.com/page"><text x="10" y="40">External</text></a>',
      '  <a class="bad-proto-rel" href="//evil.example/x"><text x="10" y="60">ProtoRel</text></a>',
      '  <a class="bad-backslash" href="/\\evil.example/x"><text x="10" y="80">Backslash</text></a>',
      '  <a class="bad-hash" href="#section"><text x="10" y="100">Hash</text></a>',
      '  <a class="bad-js" href="javascript:alert(1)"><text x="10" y="120">JS</text></a>',
      '  <a class="bad-rel" href="relative/path"><text x="10" y="140">Rel</text></a>',
      '</svg>',
    ].join('')

    const input = makeOpenInput({ svgMarkup: linkedSvg })
    handles.open(input)

    const siteLink = els.surfaceEl.querySelector<SVGElement>('a.site-link')!
    const siteLinkText = els.surfaceEl.querySelector<SVGElement>('.site-link-text')!
    const plainShape = els.surfaceEl.querySelector<SVGElement>('.plain-shape')!

    // defaultPrevented === true keeps dialog open.
    const preventOnce = (event: Event) => event.preventDefault()
    siteLink.addEventListener('click', preventOnce, { once: true })
    const preventedClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    siteLinkText.dispatchEvent(preventedClick)
    expect(preventedClick.defaultPrevented).toBe(true)
    expect(els.dialogEl.open).toBe(true)

    // Modifier keys and non-primary mouse buttons keep dialog open.
    for (const init of [
      { button: 0, shiftKey: true },
      { button: 0, altKey: true },
      { button: 0, metaKey: true },
      { button: 0, ctrlKey: true },
      { button: 1 },
      { button: 2 },
    ]) {
      siteLinkText.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }))
      expect(els.dialogEl.open).toBe(true)
    }

    // Non-anchor click inside stageEl keeps dialog open.
    plainShape.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }))
    expect(els.dialogEl.open).toBe(true)

    // External and disallowed hrefs leave dialog open.
    for (const selector of [
      'a.ext-link',
      'a.bad-proto-rel',
      'a.bad-backslash',
      'a.bad-hash',
      'a.bad-js',
      'a.bad-rel',
    ]) {
      const anchor = els.surfaceEl.querySelector<SVGElement>(selector)!
      const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
      anchor.dispatchEvent(clickEvent)
      expect(els.dialogEl.open).toBe(true)
    }

    // Nested <text> inside allowed /docs/page/ closes without preventDefault() and skips focus restore.
    const focusSink = document.createElement('button')
    document.body.appendChild(focusSink)
    focusSink.focus()
    const triggerFocusSpy = vi.spyOn(input.triggerButton, 'focus')

    const navClick = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    siteLinkText.dispatchEvent(navClick)

    expect(navClick.defaultPrevented).toBe(false)
    expect(els.dialogEl.open).toBe(false)
    expect(triggerFocusSpy).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(focusSink)
  })

  it('passes an isStale predicate to copyControl.copy that tracks disposal, close, and reopen', () => {
    let disposed = false
    const { handles, els, copyControl } = mountDialog({
      isDisposed: () => disposed,
    })

    const input1 = makeOpenInput({ source: 'flowchart LR\n  Card1 --> End' })
    const input2 = makeOpenInput({ source: 'flowchart LR\n  Card2 --> End' })

    // 1. Live -> false, disposed -> true.
    handles.open(input1)
    els.copyBtn.click()
    const firstCall = copyControl.copyCalls[0]!
    expect(firstCall.text).toBe(input1.source)
    expect(firstCall.isStale()).toBe(false)

    disposed = true
    expect(firstCall.isStale()).toBe(true)
    disposed = false
    expect(firstCall.isStale()).toBe(false)

    // 2. Closed -> true.
    els.closeBtn.click()
    expect(firstCall.isStale()).toBe(true)

    // 3. Reopen card 1, click copy, then reopen card 2 -> card 1 predicate becomes true, card 2 is false.
    handles.open(input1)
    els.copyBtn.click()
    const card1Stale = copyControl.copyCalls[1]!.isStale
    expect(card1Stale()).toBe(false)

    handles.open(input2)
    expect(card1Stale()).toBe(true)

    els.copyBtn.click()
    const card2Call = copyControl.copyCalls[2]!
    expect(card2Call.text).toBe(input2.source)
    expect(card2Call.isStale()).toBe(false)
  })

  it('downloads resolved live SVG and falls back to staging svgMarkup inside cardEl when surface SVG is removed', async () => {
    const { handles, els } = mountDialog()
    const dlSpy = spyOnBlobDownloads('blob:panzoom-dl-')
    const input = makeOpenInput()
    input.cardEl.style.setProperty('--pele-bg', '#123456')

    handles.open(input)

    // 1. Live SVG export from surfaceEl.
    els.downloadBtn.click()
    expect(dlSpy.blobs).toHaveLength(1)
    expect(dlSpy.clicked[0]!.download).toBe('diagram.svg')
    const liveExport = await dlSpy.blobs[0]!.text()
    expect(liveExport).toContain('<svg')
    expect(liveExport).toContain('<rect ')
    expect(liveExport).toContain('Alpha Node')
    expect(liveExport).not.toContain('var(--pele-')

    // 2. Remove live <svg> while active -> falls back to activeSession.svgMarkup staged inside cardEl.
    els.surfaceEl.innerHTML = ''
    const appendSpy = vi.spyOn(input.cardEl, 'appendChild')
    els.downloadBtn.click()

    expect(appendSpy).toHaveBeenCalledTimes(1)
    expect(dlSpy.blobs).toHaveLength(2)
    expect(dlSpy.clicked[1]!.download).toBe('diagram.svg')
    const fallbackExport = await dlSpy.blobs[1]!.text()
    expect(fallbackExport).toContain('<svg')
    expect(fallbackExport).toContain('<rect ')
    expect(fallbackExport).toContain('fill="#123456"')
    expect(fallbackExport).toContain('Alpha Node')
    expect(fallbackExport).not.toContain('var(--pele-')
  })

  it('syncs the zoom label on keyboard shortcuts and viewport resize changes', async () => {
    installControllableResizeObserver()
    const { handles, els } = mountDialog()

    handles.open(makeOpenInput({
      naturalSize: { w: 400, h: 200 },
    }))
    expect(els.labelEl.textContent).toBe('192%')

    // Keyboard shortcuts on dialogEl drive onZoomChange -> updateZoomLabel.
    const key1 = new KeyboardEvent('keydown', { key: '1', bubbles: true, cancelable: true })
    els.dialogEl.dispatchEvent(key1)
    expect(key1.defaultPrevented).toBe(true)
    expect(els.labelEl.textContent).toBe('100%')

    const keyPlus = new KeyboardEvent('keydown', { key: '+', bubbles: true, cancelable: true })
    els.dialogEl.dispatchEvent(keyPlus)
    expect(keyPlus.defaultPrevented).toBe(true)
    expect(els.labelEl.textContent).toBe('125%')

    const keyMinus = new KeyboardEvent('keydown', { key: '-', bubbles: true, cancelable: true })
    els.dialogEl.dispatchEvent(keyMinus)
    expect(keyMinus.defaultPrevented).toBe(true)
    expect(els.labelEl.textContent).toBe('100%')

    const keyZero = new KeyboardEvent('keydown', { key: '0', bubbles: true, cancelable: true })
    els.dialogEl.dispatchEvent(keyZero)
    expect(keyZero.defaultPrevented).toBe(true)
    expect(els.labelEl.textContent).toBe('192%')

    // Viewport resize drives onFitScaleChange -> updateZoomLabel.
    // 232x260 minus padding (44 top, 16 right/bottom/left) -> 200x200 -> 200/400 = 0.5 -> 50%.
    stubBoundingRect(els.viewportEl, 232, 260)
    await triggerResizeObserverFor(els.viewportEl)
    expect(els.labelEl.textContent).toBe('50%')
  })

  it('destroys cleanly while open, before open, and when called twice', () => {
    // 1. Destroy while open: destroys controller, resets copyControl, skips focus restore, closes and removes dialog.
    const openRun = mountDialog()
    const input = makeOpenInput()
    const focusSink = document.createElement('button')
    document.body.appendChild(focusSink)
    focusSink.focus()
    const triggerFocusSpy = vi.spyOn(input.triggerButton, 'focus')

    openRun.handles.open(input)
    expect(openRun.els.dialogEl.open).toBe(true)
    expect(openRun.els.surfaceEl.style.touchAction).toBe('none')

    openRun.handles.destroy()

    expect(openRun.els.dialogEl.open).toBe(false)
    expect(openRun.els.dialogEl.isConnected).toBe(false)
    expect(openRun.els.surfaceEl.innerHTML).toBe('')
    expect(openRun.els.surfaceEl.style.touchAction).toBe('')
    expect(openRun.copyControl.resetCount).toBe(1)
    expect(triggerFocusSpy).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(focusSink)

    const postDestroyZoom = new KeyboardEvent('keydown', { key: '+', bubbles: true, cancelable: true })
    openRun.els.dialogEl.dispatchEvent(postDestroyZoom)
    expect(postDestroyZoom.defaultPrevented).toBe(false)

    // Calling destroy() a second time is idempotent.
    expect(() => openRun.handles.destroy()).not.toThrow()
    expect(openRun.copyControl.resetCount).toBe(1)

    // 2. Destroy before open: removes dialog cleanly without calling copyControl.reset.
    const unopenedRun = mountDialog()
    expect(unopenedRun.els.dialogEl.isConnected).toBe(true)
    expect(() => unopenedRun.handles.destroy()).not.toThrow()
    expect(unopenedRun.els.dialogEl.isConnected).toBe(false)
    expect(unopenedRun.copyControl.resetCount).toBe(0)
  })
})
