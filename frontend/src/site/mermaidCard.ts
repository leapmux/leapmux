import type { PanZoomController } from '../components/common/panZoomController'
import type { Size2D } from '../components/common/panZoomMath'
import { render } from 'pele/core'
import designTokens from '../../../contracts/design-tokens.json'
import { createPanZoomController } from '../components/common/panZoomController'
import { zoomIn, zoomLabel, zoomOut } from '../components/common/panZoomMath'
import { stripMermaidSeriesOverrides } from '../lib/mermaidPreprocess'
import { buildSitePeleRenderOptions } from '../lib/mermaidRenderOptions'
import { sanitizePeleSvgForSite } from '../lib/mermaidSanitizeCore'
import { downloadResolvedSvgBlob, downloadResolvedSvgMarkupBlob } from '../lib/mermaidSvgExport'

declare global {
  interface Window {
    __lmMermaidCardsWired?: boolean
  }
}

export interface InitSiteMermaidCardsOptions {
  waitForFonts?: () => Promise<void>
  fontTimeoutMs?: number
}

const DEFAULT_FONT_TIMEOUT_MS = 1500
const COPY_FEEDBACK_MS = 1800
const PANZOOM_EXCLUDE_CLASS = 'panzoom-exclude'

const ICON_COPY_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>'
const ICON_CHECK_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>'
const ICON_DOWNLOAD_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" x2="12" y1="15" y2="3"/></svg>'
const ICON_ZOOM_IN_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><line x1="21" x2="16.65" y1="21" y2="16.65"/><line x1="11" x2="11" y1="8" y2="14"/><line x1="8" x2="14" y1="11" y2="11"/></svg>'
const ICON_ZOOM_OUT_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><line x1="21" x2="16.65" y1="21" y2="16.65"/><line x1="8" x2="14" y1="11" y2="11"/></svg>'
const ICON_FIT_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" x2="14" y1="3" y2="10"/><line x1="3" x2="10" y1="21" y2="14"/></svg>'
const ICON_CLOSE_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="18" x2="6" y1="6" y2="18"/><line x1="6" x2="18" y1="6" y2="18"/></svg>'

interface CopyTimerSlot {
  timerId: ReturnType<typeof setTimeout> | undefined
  button: HTMLButtonElement
}

interface CardRecord {
  cardEl: HTMLElement
  stageEl: HTMLElement
  errorEl: HTMLElement
  diagramRadio: HTMLButtonElement
  sourceRadio: HTMLButtonElement
  copyBtn: HTMLButtonElement
  downloadBtn: HTMLButtonElement
  expandBtn: HTMLButtonElement
  source: string
  svgMarkup: string | null
  naturalSize: Size2D | null
  userSelectedView: 'diagram' | 'source' | null
  hasError: boolean
  copySlot: CopyTimerSlot
  unbindListeners: () => void
}

interface ActiveDialogSession {
  controller: PanZoomController
  triggerButton: HTMLButtonElement
  cardEl: HTMLElement
  source: string
  svgMarkup: string
  skipFocusRestore: boolean
}

interface SharedDialogHandles {
  dialogEl: HTMLDialogElement
  viewportEl: HTMLDivElement
  stageEl: HTMLDivElement
  surfaceEl: HTMLDivElement
  labelEl: HTMLSpanElement
  copySlot: CopyTimerSlot
  open: (card: CardRecord, triggerButton: HTMLButtonElement) => void
  destroy: () => void
}

function resetCopyButton(slot: CopyTimerSlot): void {
  if (slot.timerId !== undefined) {
    clearTimeout(slot.timerId)
    slot.timerId = undefined
  }
  slot.button.innerHTML = ICON_COPY_SVG
  slot.button.setAttribute('aria-label', 'Copy source')
  slot.button.setAttribute('title', 'Copy source')
  slot.button.classList.remove('is-copied')
}

function markCopyButtonCopied(slot: CopyTimerSlot, isDisposed: () => boolean): void {
  if (isDisposed())
    return
  if (slot.timerId !== undefined)
    clearTimeout(slot.timerId)
  slot.button.innerHTML = ICON_CHECK_SVG
  slot.button.setAttribute('aria-label', 'Copied')
  slot.button.setAttribute('title', 'Copied')
  slot.button.classList.add('is-copied')
  slot.timerId = setTimeout(() => {
    slot.timerId = undefined
    if (!isDisposed())
      resetCopyButton(slot)
  }, COPY_FEEDBACK_MS)
}

function fallbackCopyViaTextarea(text: string, button: HTMLButtonElement): boolean {
  const container = button.closest('dialog') ?? document.body
  const ta = document.createElement('textarea')
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.top = '0'
  ta.style.left = '0'
  ta.style.opacity = '0'
  container.appendChild(ta)
  ta.focus({ preventScroll: true })
  ta.select()
  ta.setSelectionRange(0, text.length)
  try {
    return typeof document.execCommand === 'function' && document.execCommand('copy')
  }
  catch {
    return false
  }
  finally {
    ta.remove()
  }
}

function copySourceWithFeedback(
  text: string,
  slot: CopyTimerSlot,
  isDisposed: () => boolean,
): void {
  const clipboard = typeof navigator !== 'undefined'
    ? navigator.clipboard
    : undefined
  if (clipboard && typeof clipboard.writeText === 'function') {
    clipboard.writeText(text).then(
      () => markCopyButtonCopied(slot, isDisposed),
      () => {
        if (!isDisposed() && fallbackCopyViaTextarea(text, slot.button))
          markCopyButtonCopied(slot, isDisposed)
      },
    )
    return
  }
  if (fallbackCopyViaTextarea(text, slot.button))
    markCopyButtonCopied(slot, isDisposed)
}

function readComputedFontStacks(sampleCard: HTMLElement | undefined): {
  fontFamily: string | undefined
  fontFamilyMono: string | undefined
} {
  const rootStyle = getComputedStyle(document.documentElement)
  const bodyStyle = document.body
    ? getComputedStyle(document.body)
    : rootStyle
  const fontFamily = (bodyStyle.fontFamily || rootStyle.fontFamily || '').trim() || undefined
  const sampleCode = sampleCard?.querySelector('code')
  const monoVar = rootStyle.getPropertyValue('--hx-font-mono').trim()
  const codeFont = sampleCode
    ? getComputedStyle(sampleCode).fontFamily.trim()
    : ''
  const fontFamilyMono = monoVar || codeFont || undefined
  return { fontFamily, fontFamilyMono }
}

function defaultWaitForFonts(): Promise<void> {
  const fonts = (document as Document & { fonts?: { ready?: Promise<unknown> } }).fonts
  if (fonts && typeof fonts.ready?.then === 'function')
    return fonts.ready.then(() => undefined, () => undefined)
  return Promise.resolve()
}

function createToolbarButton(
  className: string,
  label: string,
  innerHtml: string,
  dataAttr: string,
): HTMLButtonElement {
  const btn = document.createElement('button')
  btn.type = 'button'
  btn.className = className
  btn.setAttribute('aria-label', label)
  btn.setAttribute('title', label)
  btn.setAttribute(dataAttr, '')
  btn.innerHTML = innerHtml
  return btn
}

function createSharedDialog(isDisposed: () => boolean): SharedDialogHandles {
  const dialogEl = document.createElement('dialog')
  dialogEl.className = 'lm-panzoom-dialog'
  dialogEl.setAttribute('aria-label', 'Mermaid diagram')

  const frameEl = document.createElement('div')
  frameEl.className = 'lm-panzoom-dialog-frame'

  const headerEl = document.createElement('div')
  headerEl.className = 'lm-panzoom-dialog-header'

  const titleEl = document.createElement('span')
  titleEl.className = 'lm-panzoom-dialog-title'
  titleEl.textContent = 'Mermaid diagram'

  const closeBtn = createToolbarButton(
    'lm-panzoom-dialog-close',
    'Close',
    ICON_CLOSE_SVG,
    'data-lm-panzoom-close',
  )
  headerEl.append(titleEl, closeBtn)

  const viewportEl = document.createElement('div')
  viewportEl.className = 'lm-panzoom-viewport'
  viewportEl.setAttribute('data-lm-panzoom-viewport', '')
  viewportEl.tabIndex = 0

  const toolbarEl = document.createElement('div')
  toolbarEl.className = `lm-panzoom-toolbar ${PANZOOM_EXCLUDE_CLASS}`
  toolbarEl.setAttribute('role', 'toolbar')
  toolbarEl.setAttribute('aria-label', 'Zoom controls')

  const zoomOutBtn = createToolbarButton('lm-panzoom-toolbar-btn', 'Zoom out', ICON_ZOOM_OUT_SVG, 'data-lm-panzoom-out')
  const labelEl = document.createElement('span')
  labelEl.className = 'lm-panzoom-label'
  labelEl.setAttribute('data-lm-panzoom-label', '')
  labelEl.textContent = 'Fit'
  const zoomInBtn = createToolbarButton('lm-panzoom-toolbar-btn', 'Zoom in', ICON_ZOOM_IN_SVG, 'data-lm-panzoom-in')
  const fitBtn = createToolbarButton('lm-panzoom-toolbar-btn', 'Fit to view', ICON_FIT_SVG, 'data-lm-panzoom-fit')
  const actualBtn = createToolbarButton('lm-panzoom-toolbar-text-btn', 'Actual size (100%)', '100%', 'data-lm-panzoom-actual')

  const dividerEl = document.createElement('span')
  dividerEl.className = 'lm-panzoom-divider'
  dividerEl.setAttribute('aria-hidden', 'true')

  const copyBtn = createToolbarButton('lm-panzoom-toolbar-btn', 'Copy source', ICON_COPY_SVG, 'data-lm-panzoom-copy')
  const downloadBtn = createToolbarButton('lm-panzoom-toolbar-btn', 'Download SVG', ICON_DOWNLOAD_SVG, 'data-lm-panzoom-download')

  toolbarEl.append(
    zoomOutBtn,
    labelEl,
    zoomInBtn,
    fitBtn,
    actualBtn,
    dividerEl,
    copyBtn,
    downloadBtn,
  )

  const stageEl = document.createElement('div')
  stageEl.className = 'lm-panzoom-stage'
  stageEl.setAttribute('data-lm-panzoom-stage', '')

  const surfaceEl = document.createElement('div')
  surfaceEl.className = 'lm-panzoom-surface'
  surfaceEl.setAttribute('data-lm-panzoom-surface', '')

  stageEl.appendChild(surfaceEl)
  viewportEl.append(toolbarEl, stageEl)
  frameEl.append(headerEl, viewportEl)
  dialogEl.appendChild(frameEl)
  document.body.appendChild(dialogEl)

  const copySlot: CopyTimerSlot = { timerId: undefined, button: copyBtn }
  let activeSession: ActiveDialogSession | null = null

  const updateZoomLabel = () => {
    if (!activeSession)
      return
    labelEl.textContent = zoomLabel(
      activeSession.controller.getZoom(),
      activeSession.controller.getFitScale(),
    )
  }

  const teardownActiveSession = (
    expectedSession: ActiveDialogSession | null,
    opts: { restoreFocus: boolean },
  ) => {
    if (!expectedSession || activeSession !== expectedSession)
      return
    activeSession = null
    expectedSession.controller.destroy()
    resetCopyButton(copySlot)
    surfaceEl.innerHTML = ''
    if (opts.restoreFocus && !expectedSession.skipFocusRestore && expectedSession.triggerButton.isConnected)
      expectedSession.triggerButton.focus()
  }

  const closeDialog = () => {
    if (typeof dialogEl.close === 'function') {
      if (dialogEl.open)
        dialogEl.close()
      else
        teardownActiveSession(activeSession, { restoreFocus: true })
    }
    else {
      dialogEl.removeAttribute('open')
      teardownActiveSession(activeSession, { restoreFocus: true })
    }
  }

  // Persistent `close` listener (never `{ once: true }`). Ignores stale async
  // `close` events that arrive after a rapid reopen while `dialogEl.open` is true.
  dialogEl.addEventListener('close', () => {
    if (dialogEl.open)
      return
    teardownActiveSession(activeSession, { restoreFocus: true })
  })

  closeBtn.addEventListener('click', () => closeDialog())

  zoomOutBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    const next = zoomOut(activeSession.controller.getZoom(), activeSession.controller.getFitScale())
    activeSession.controller.setZoom(next)
    updateZoomLabel()
  })

  zoomInBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    const next = zoomIn(activeSession.controller.getZoom(), activeSession.controller.getFitScale())
    activeSession.controller.setZoom(next)
    updateZoomLabel()
  })

  fitBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    activeSession.controller.setZoom('fit', { forceRefit: true })
    updateZoomLabel()
  })

  actualBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    activeSession.controller.setZoom('actual')
    updateZoomLabel()
  })

  copyBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    copySourceWithFeedback(activeSession.source, copySlot, isDisposed)
  })

  downloadBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    const liveSvg = surfaceEl.querySelector<SVGSVGElement>('svg')
    if (liveSvg)
      downloadResolvedSvgBlob(liveSvg)
    else
      downloadResolvedSvgMarkupBlob(activeSession.svgMarkup, activeSession.cardEl)
  })

  // Bubble-phase SVG anchor click: close modal cleanly before same-origin
  // `/...` navigation without calling `preventDefault()` or snapping focus back
  // to the inline Expand trigger. PanZoom suppresses clicks after >4px drags in
  // capture phase before this listener runs.
  stageEl.addEventListener('click', (event) => {
    if (!activeSession || event.defaultPrevented)
      return
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
      return
    const target = event.target instanceof Element
      ? event.target
      : null
    const anchor = target?.closest('svg a[href]')
    if (!anchor)
      return
    const href = anchor.getAttribute('href') ?? ''
    if (!href.startsWith('/') || href.startsWith('//'))
      return
    activeSession.skipFocusRestore = true
    closeDialog()
  })

  const open = (card: CardRecord, triggerButton: HTMLButtonElement) => {
    if (isDisposed() || !card.svgMarkup)
      return

    teardownActiveSession(activeSession, { restoreFocus: false })

    surfaceEl.innerHTML = card.svgMarkup
    const svgEl = surfaceEl.querySelector<SVGSVGElement>('svg')
    if (svgEl) {
      svgEl.setAttribute('data-selectable-svg', '')
      if (card.naturalSize) {
        svgEl.style.width = `${card.naturalSize.w}px`
        svgEl.style.height = `${card.naturalSize.h}px`
      }
    }

    // Open the modal dialog BEFORE instantiating PanZoom so the viewport has
    // non-zero layout dimensions for initial fit-scale calculation.
    if (typeof dialogEl.showModal === 'function') {
      if (dialogEl.open) {
        let isModal = false
        try {
          isModal = dialogEl.matches(':modal')
        }
        catch {
          // jsdom does not implement `:modal`; treat an already-open stubbed dialog as modal.
          isModal = true
        }
        if (!isModal) {
          if (typeof dialogEl.close === 'function')
            dialogEl.close()
          else
            dialogEl.removeAttribute('open')
        }
      }
      if (!dialogEl.open)
        dialogEl.showModal()
    }
    else {
      dialogEl.setAttribute('open', '')
    }

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      keyboardTargetEl: dialogEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: {
        top: designTokens.richCard.floatingToolbarClearancePx,
        right: 16,
        bottom: 16,
        left: 16,
      },
      allowTextSelection: true,
      initialZoom: 'fit',
      contentSize: card.naturalSize,
      onZoomChange: () => updateZoomLabel(),
      onFitScaleChange: () => updateZoomLabel(),
    })

    activeSession = {
      controller,
      triggerButton,
      cardEl: card.cardEl,
      source: card.source,
      svgMarkup: card.svgMarkup,
      skipFocusRestore: false,
    }
    updateZoomLabel()
  }

  const destroy = () => {
    teardownActiveSession(activeSession, { restoreFocus: false })
    if (typeof dialogEl.close === 'function' && dialogEl.open)
      dialogEl.close()
    else
      dialogEl.removeAttribute('open')
    dialogEl.remove()
  }

  return {
    dialogEl,
    viewportEl,
    stageEl,
    surfaceEl,
    labelEl,
    copySlot,
    open,
    destroy,
  }
}

function syncCardRadios(record: CardRecord, active: 'diagram' | 'source', focusActive = false): void {
  const diagramDisabled = record.hasError
  if (diagramDisabled) {
    record.diagramRadio.setAttribute('aria-disabled', 'true')
    record.diagramRadio.setAttribute('aria-checked', 'false')
    record.diagramRadio.tabIndex = -1
    record.sourceRadio.setAttribute('aria-checked', 'true')
    record.sourceRadio.tabIndex = 0
    if (focusActive)
      record.sourceRadio.focus()
    return
  }

  record.diagramRadio.removeAttribute('aria-disabled')
  const diagramActive = active === 'diagram'
  record.diagramRadio.setAttribute('aria-checked', diagramActive
    ? 'true'
    : 'false')
  record.diagramRadio.tabIndex = diagramActive
    ? 0
    : -1
  record.sourceRadio.setAttribute('aria-checked', diagramActive
    ? 'false'
    : 'true')
  record.sourceRadio.tabIndex = diagramActive
    ? -1
    : 0
  if (focusActive) {
    if (diagramActive)
      record.diagramRadio.focus()
    else
      record.sourceRadio.focus()
  }
}

function applyCardError(record: CardRecord, message: string): void {
  record.hasError = true
  record.svgMarkup = null
  record.naturalSize = null
  record.stageEl.innerHTML = ''
  record.downloadBtn.hidden = true
  record.expandBtn.hidden = true
  record.errorEl.textContent = message
  record.errorEl.hidden = false
  record.cardEl.dataset.lmMermaidState = 'error'
  syncCardRadios(record, 'source')
}

function collectUnboundCards(root: Document | Element): HTMLElement[] {
  const cards: HTMLElement[] = []
  if (root instanceof Element && root.matches('[data-lm-mermaid-card]') && !root.hasAttribute('data-lm-mermaid-bound'))
    cards.push(root as HTMLElement)
  for (const el of root.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]')) {
    if (!el.hasAttribute('data-lm-mermaid-bound'))
      cards.push(el)
  }
  return cards
}

/**
 * Idempotently enhance every `[data-lm-mermaid-card]` inside `root` with
 * browser-side Pele SVG rendering, Warm Precision view toggles, copy/export
 * controls, and a shared native PanZoom `<dialog>`.
 *
 * Returns a cleanup function that cancels pending timers, removes listeners,
 * and destroys the shared dialog created by this invocation.
 */
export function initSiteMermaidCards(
  root: Document | Element = document,
  options?: InitSiteMermaidCardsOptions,
): () => void {
  let disposed = false
  const isDisposed = () => disposed

  const cardEls = collectUnboundCards(root)
  const records: CardRecord[] = []
  let sharedDialog: SharedDialogHandles | null = null

  const ensureDialog = (): SharedDialogHandles => {
    if (!sharedDialog)
      sharedDialog = createSharedDialog(isDisposed)
    return sharedDialog
  }

  for (const cardEl of cardEls) {
    const stageEl = cardEl.querySelector<HTMLElement>('[data-lm-mermaid-stage]')
    const errorEl = cardEl.querySelector<HTMLElement>('[data-lm-mermaid-error]')
    const sourceTextEl = cardEl.querySelector<HTMLElement>('[data-lm-mermaid-source-text]')
    const diagramRadio = cardEl.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="diagram"]')
    const sourceRadio = cardEl.querySelector<HTMLButtonElement>('[data-lm-mermaid-view="source"]')
    const copyBtn = cardEl.querySelector<HTMLButtonElement>('[data-lm-mermaid-copy]')
    const downloadBtn = cardEl.querySelector<HTMLButtonElement>('[data-lm-mermaid-download]')
    const expandBtn = cardEl.querySelector<HTMLButtonElement>('[data-lm-mermaid-expand]')
    if (!stageEl || !errorEl || !sourceTextEl || !diagramRadio || !sourceRadio || !copyBtn || !downloadBtn || !expandBtn)
      continue

    cardEl.setAttribute('data-lm-mermaid-bound', '')
    const source = sourceTextEl.textContent ?? ''

    const record: CardRecord = {
      cardEl,
      stageEl,
      errorEl,
      diagramRadio,
      sourceRadio,
      copyBtn,
      downloadBtn,
      expandBtn,
      source,
      svgMarkup: null,
      naturalSize: null,
      userSelectedView: null,
      hasError: false,
      copySlot: { timerId: undefined, button: copyBtn },
      unbindListeners: () => {},
    }

    const selectView = (view: 'diagram' | 'source', focusActive: boolean) => {
      if (view === 'diagram' && (record.hasError || diagramRadio.getAttribute('aria-disabled') === 'true'))
        return
      record.userSelectedView = view
      if (view === 'source') {
        cardEl.dataset.lmMermaidState = 'source'
      }
      else {
        cardEl.dataset.lmMermaidState = record.svgMarkup
          ? 'diagram'
          : 'pending'
      }
      syncCardRadios(record, view, focusActive)
    }

    const onDiagramClick = () => selectView('diagram', false)
    const onSourceClick = () => selectView('source', false)

    const onRadioKeyDown = (event: KeyboardEvent) => {
      let next: 'diagram' | 'source' | null = null
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown' || event.key === 'End')
        next = 'source'
      else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp' || event.key === 'Home')
        next = 'diagram'
      if (!next)
        return
      event.preventDefault()
      if (next === 'diagram' && (record.hasError || diagramRadio.getAttribute('aria-disabled') === 'true'))
        return
      selectView(next, true)
    }

    const onCopyClick = () => {
      copySourceWithFeedback(record.source, record.copySlot, isDisposed)
    }

    const onDownloadClick = () => {
      if (!record.svgMarkup)
        return
      if (cardEl.dataset.lmMermaidState === 'diagram') {
        const liveSvg = stageEl.querySelector<SVGSVGElement>('svg')
        if (liveSvg) {
          downloadResolvedSvgBlob(liveSvg)
          return
        }
      }
      downloadResolvedSvgMarkupBlob(record.svgMarkup, cardEl)
    }

    const onExpandClick = () => {
      if (!record.svgMarkup)
        return
      ensureDialog().open(record, expandBtn)
    }

    record.unbindListeners = () => {
      diagramRadio.removeEventListener('click', onDiagramClick)
      sourceRadio.removeEventListener('click', onSourceClick)
      diagramRadio.removeEventListener('keydown', onRadioKeyDown)
      sourceRadio.removeEventListener('keydown', onRadioKeyDown)
      copyBtn.removeEventListener('click', onCopyClick)
      downloadBtn.removeEventListener('click', onDownloadClick)
      expandBtn.removeEventListener('click', onExpandClick)
    }

    diagramRadio.addEventListener('click', onDiagramClick)
    sourceRadio.addEventListener('click', onSourceClick)
    diagramRadio.addEventListener('keydown', onRadioKeyDown)
    sourceRadio.addEventListener('keydown', onRadioKeyDown)
    copyBtn.addEventListener('click', onCopyClick)
    downloadBtn.addEventListener('click', onDownloadClick)
    expandBtn.addEventListener('click', onExpandClick)
    records.push(record)
  }

  if (records.length === 0)
    return () => { disposed = true }

  let batchRendered = false
  let fontTimerId: ReturnType<typeof setTimeout> | undefined

  const clearFontTimer = () => {
    if (fontTimerId !== undefined) {
      clearTimeout(fontTimerId)
      fontTimerId = undefined
    }
  }

  const renderAllCards = () => {
    if (disposed || batchRendered)
      return
    batchRendered = true
    clearFontTimer()
    window.removeEventListener('beforeprint', onBeforePrint)

    const { fontFamily, fontFamilyMono } = readComputedFontStacks(records[0]?.cardEl)
    const renderOptions = buildSitePeleRenderOptions({ fontFamily, fontFamilyMono })

    for (const record of records) {
      if (disposed)
        return
      if (!record.source.trim()) {
        applyCardError(record, 'Could not render diagram: Mermaid source is empty.')
        continue
      }
      try {
        const preprocessed = stripMermaidSeriesOverrides(record.source)
        const rendered = render(preprocessed, renderOptions)
        const cleanSvg = sanitizePeleSvgForSite(rendered.svg)
        if (disposed)
          return
        record.svgMarkup = cleanSvg
        record.naturalSize = rendered.width > 0 && rendered.height > 0
          ? { w: rendered.width, h: rendered.height }
          : null
        record.hasError = false
        record.stageEl.innerHTML = cleanSvg
        const svgEl = record.stageEl.querySelector<SVGSVGElement>('svg')
        if (svgEl)
          svgEl.setAttribute('data-selectable-svg', '')
        record.errorEl.hidden = true
        record.errorEl.textContent = ''
        record.downloadBtn.hidden = false
        record.expandBtn.hidden = false

        if (record.userSelectedView === 'source') {
          record.cardEl.dataset.lmMermaidState = 'source'
          syncCardRadios(record, 'source')
        }
        else {
          record.cardEl.dataset.lmMermaidState = 'diagram'
          syncCardRadios(record, 'diagram')
        }
      }
      catch (err) {
        if (disposed)
          return
        const detail = err instanceof Error && err.message
          ? err.message
          : 'Unable to render Mermaid diagram.'
        applyCardError(record, `Could not render diagram: ${detail}`)
      }
    }
  }

  function onBeforePrint() {
    renderAllCards()
  }

  const fontTimeoutMs = options?.fontTimeoutMs ?? DEFAULT_FONT_TIMEOUT_MS
  fontTimerId = setTimeout(renderAllCards, fontTimeoutMs)
  window.addEventListener('beforeprint', onBeforePrint)

  const waitForFonts = options?.waitForFonts ?? defaultWaitForFonts
  Promise.resolve()
    .then(() => waitForFonts())
    .then(renderAllCards, renderAllCards)

  return () => {
    if (disposed)
      return
    disposed = true
    clearFontTimer()
    window.removeEventListener('beforeprint', onBeforePrint)
    for (const record of records) {
      record.unbindListeners()
      resetCopyButton(record.copySlot)
    }
    sharedDialog?.destroy()
    sharedDialog = null
  }
}

/**
 * Boot site Mermaid cards once per page load. Safe to call repeatedly.
 */
export function bootSiteMermaidCards(): void {
  if (typeof window === 'undefined' || typeof document === 'undefined')
    return
  if (window.__lmMermaidCardsWired)
    return
  window.__lmMermaidCardsWired = true
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', () => {
      initSiteMermaidCards()
    }, { once: true })
  }
  else {
    initSiteMermaidCards()
  }
}
