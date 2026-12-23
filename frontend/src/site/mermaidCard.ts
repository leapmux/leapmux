import type { Size2D } from '../components/common/panZoomMath'
import type { PanZoomDialogCopyControl, SharedDialogHandles } from './panZoomDialog'
import { render } from 'pele/core'
import { copyWithTemporaryTextArea } from '../lib/clipboardCore'
import { stripMermaidSeriesOverrides } from '../lib/mermaidPreprocess'
import { buildSitePeleRenderOptions } from '../lib/mermaidRenderOptions'
import { sanitizePeleSvgForSite } from '../lib/mermaidSanitizeCore'
import { downloadResolvedSvgBlob } from '../lib/mermaidSvgExport'
import { nextRovingValue } from '../lib/rovingFocus'
import { MERMAID_CARD_ICONS } from './mermaidIcons'
import { createPanZoomDialog } from './panZoomDialog'
import { siteText } from './siteText'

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
const WIDE_DIAGRAM_THRESHOLD_PX = 540
const WIDE_DIAGRAM_MIN_WIDTH_RATIO = 0.72
const WIDE_DIAGRAM_MIN_WIDTH_CAP_PX = 640

interface CopyTimerSlot {
  timerId: ReturnType<typeof setTimeout> | undefined
  button: HTMLButtonElement
}

type CardView = 'diagram' | 'source'

type CardStatus
  = | { kind: 'pending' }
    | { kind: 'ready', svgMarkup: string, naturalSize: Size2D | null }
    | { kind: 'error', message: string }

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
  status: CardStatus
  activeView: CardView
  userSelectedView: CardView | null
  copySlot: CopyTimerSlot
  unbindListeners: () => void
}

function resetCopyButton(slot: CopyTimerSlot): void {
  if (slot.timerId !== undefined) {
    clearTimeout(slot.timerId)
    slot.timerId = undefined
  }
  slot.button.innerHTML = MERMAID_CARD_ICONS.copy
  slot.button.setAttribute('aria-label', siteText('Copy Source'))
  slot.button.setAttribute('title', siteText('Copy Source'))
  slot.button.classList.remove('is-copied')
}

function markCopyButtonCopied(slot: CopyTimerSlot, isStale: () => boolean): void {
  if (isStale())
    return
  if (slot.timerId !== undefined)
    clearTimeout(slot.timerId)
  slot.button.innerHTML = MERMAID_CARD_ICONS.check
  slot.button.setAttribute('aria-label', siteText('Copied'))
  slot.button.setAttribute('title', siteText('Copied'))
  slot.button.classList.add('is-copied')
  slot.timerId = setTimeout(() => {
    slot.timerId = undefined
    if (!isStale())
      resetCopyButton(slot)
  }, COPY_FEEDBACK_MS)
}

function fallbackCopyViaTextarea(text: string, button: HTMLButtonElement): boolean {
  return copyWithTemporaryTextArea(text, {
    container: button.closest('dialog') ?? document.body,
    restoreFocusTo: button,
  })
}

function copySourceWithFeedback(
  text: string,
  slot: CopyTimerSlot,
  isStale: () => boolean,
): void {
  const clipboard = typeof navigator !== 'undefined'
    ? navigator.clipboard
    : undefined
  if (clipboard && typeof clipboard.writeText === 'function') {
    clipboard.writeText(text).then(
      () => markCopyButtonCopied(slot, isStale),
      () => {
        if (!isStale() && fallbackCopyViaTextarea(text, slot.button))
          markCopyButtonCopied(slot, isStale)
      },
    )
    return
  }
  if (fallbackCopyViaTextarea(text, slot.button))
    markCopyButtonCopied(slot, isStale)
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
  const monoVar = rootStyle.getPropertyValue('--hx-font-mono').trim()
  const fontFamilyMono = monoVar || (() => {
    const sampleCode = sampleCard?.querySelector('code')
    return sampleCode
      ? getComputedStyle(sampleCode).fontFamily.trim()
      : ''
  })() || undefined
  return { fontFamily, fontFamilyMono }
}

function defaultWaitForFonts(stacks: {
  fontFamily: string | undefined
  fontFamilyMono: string | undefined
}): Promise<void> {
  const fonts = (document as Document & {
    fonts?: {
      ready?: Promise<unknown>
      load?: (font: string) => Promise<unknown> | undefined
    }
  }).fonts
  if (!fonts)
    return Promise.resolve()
  const pending: Array<Promise<unknown>> = []
  if (typeof fonts.load === 'function') {
    for (const family of [stacks.fontFamily, stacks.fontFamilyMono]) {
      if (!family)
        continue
      try {
        const loaded = fonts.load(`14px ${family}`)
        if (typeof loaded?.then === 'function')
          pending.push(loaded.then(() => undefined, () => undefined))
      }
      catch {
        // Ignore unparseable font descriptors so rendering never stalls.
      }
    }
  }
  if (typeof fonts.ready?.then === 'function')
    pending.push(fonts.ready.then(() => undefined, () => undefined))
  return pending.length > 0
    ? Promise.all(pending).then(() => undefined)
    : Promise.resolve()
}

function createCopyControl(button: HTMLButtonElement): PanZoomDialogCopyControl {
  const slot: CopyTimerSlot = { timerId: undefined, button }
  return {
    copy: (text, isStale) => copySourceWithFeedback(text, slot, isStale),
    reset: () => resetCopyButton(slot),
  }
}

function syncCardDom(record: CardRecord, opts?: { focusActive?: boolean }): void {
  const focusActive = Boolean(opts?.focusActive)
  const isReady = record.status.kind === 'ready'

  record.downloadBtn.hidden = !isReady
  record.expandBtn.hidden = !isReady
  if (record.status.kind === 'error') {
    record.errorEl.textContent = record.status.message
    record.errorEl.hidden = false
    record.cardEl.dataset.lmMermaidState = 'error'
    record.stageEl.style.removeProperty('--lm-mermaid-min-w')
    record.diagramRadio.setAttribute('aria-disabled', 'true')
    record.diagramRadio.setAttribute('aria-checked', 'false')
    record.diagramRadio.tabIndex = -1
    record.sourceRadio.setAttribute('aria-checked', 'true')
    record.sourceRadio.tabIndex = 0
    if (focusActive)
      record.sourceRadio.focus()
    return
  }

  record.errorEl.textContent = ''
  record.errorEl.hidden = true
  record.diagramRadio.removeAttribute('aria-disabled')

  if (record.activeView === 'source') {
    record.cardEl.dataset.lmMermaidState = 'source'
  }
  else {
    record.cardEl.dataset.lmMermaidState = isReady
      ? 'diagram'
      : 'pending'
  }

  const diagramActive = record.activeView === 'diagram'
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
  record.status = { kind: 'error', message }
  record.activeView = 'source'
  record.stageEl.innerHTML = ''
  syncCardDom(record)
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
 * clears binding markers so cards can be initialized again, and destroys the
 * shared dialog created by this invocation.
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
      status: { kind: 'pending' },
      activeView: 'diagram',
      userSelectedView: null,
      copySlot: { timerId: undefined, button: copyBtn },
      unbindListeners: () => {},
    }

    const selectView = (view: CardView, focusActive: boolean) => {
      if (view === 'diagram' && record.status.kind === 'error')
        return
      record.userSelectedView = view
      record.activeView = view
      syncCardDom(record, { focusActive })
    }

    const onDiagramClick = () => selectView('diagram', false)
    const onSourceClick = () => selectView('source', false)

    const onRadioKeyDown = (event: KeyboardEvent) => {
      const enabledViews: readonly CardView[] = record.status.kind === 'error'
        ? ['source']
        : ['diagram', 'source']
      const dest = nextRovingValue(enabledViews, record.activeView, event)
      if (!dest)
        return
      event.preventDefault()
      selectView(dest.value, true)
    }

    const onCopyClick = () => {
      copySourceWithFeedback(record.source, record.copySlot, isDisposed)
    }

    const onDownloadClick = () => {
      if (record.status.kind !== 'ready')
        return
      downloadResolvedSvgBlob({
        svgEl: record.activeView === 'diagram'
          ? stageEl.querySelector<SVGSVGElement>('svg')
          : null,
        svgMarkup: record.status.svgMarkup,
        hostParent: cardEl,
      })
    }

    const onExpandClick = () => {
      if (record.status.kind !== 'ready')
        return
      sharedDialog ??= createPanZoomDialog({
        isDisposed,
        createCopyControl,
      })
      sharedDialog.open({
        cardEl: record.cardEl,
        source: record.source,
        svgMarkup: record.status.svgMarkup,
        naturalSize: record.status.naturalSize,
        triggerButton: expandBtn,
      })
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

  const renderAllCards = (): void => {
    if (disposed || batchRendered)
      return
    batchRendered = true
    clearFontTimer()
    window.removeEventListener('beforeprint', renderAllCards)

    const { fontFamily, fontFamilyMono } = readComputedFontStacks(records[0]?.cardEl)
    const renderOptions = buildSitePeleRenderOptions({ fontFamily, fontFamilyMono })
    const renderCache = new Map<string, { svgMarkup: string, naturalSize: Size2D | null }>()

    for (const record of records) {
      if (disposed)
        return
      if (!record.source.trim()) {
        applyCardError(record, siteText('Could not render diagram: {reason}').replace('{reason}', siteText('Mermaid source is empty.')))
        continue
      }
      try {
        let cached = renderCache.get(record.source)
        if (!cached) {
          const preprocessed = stripMermaidSeriesOverrides(record.source)
          const rendered = render(preprocessed, renderOptions)
          const cleanSvg = sanitizePeleSvgForSite(rendered.svg)
          if (disposed)
            return
          cached = {
            svgMarkup: cleanSvg,
            naturalSize: rendered.width > 0 && rendered.height > 0
              ? { w: rendered.width, h: rendered.height }
              : null,
          }
          renderCache.set(record.source, cached)
        }

        record.status = {
          kind: 'ready',
          svgMarkup: cached.svgMarkup,
          naturalSize: cached.naturalSize,
        }
        record.activeView = record.userSelectedView === 'source'
          ? 'source'
          : 'diagram'
        record.stageEl.innerHTML = cached.svgMarkup
        if (cached.naturalSize && cached.naturalSize.w > WIDE_DIAGRAM_THRESHOLD_PX) {
          const minW = Math.min(
            Math.round(cached.naturalSize.w * WIDE_DIAGRAM_MIN_WIDTH_RATIO),
            WIDE_DIAGRAM_MIN_WIDTH_CAP_PX,
          )
          record.stageEl.style.setProperty('--lm-mermaid-min-w', `${minW}px`)
        }
        else {
          record.stageEl.style.removeProperty('--lm-mermaid-min-w')
        }
        const svgEl = record.stageEl.querySelector<SVGSVGElement>('svg')
        if (svgEl)
          svgEl.setAttribute('data-selectable-svg', '')
        syncCardDom(record)
      }
      catch (err) {
        if (disposed)
          return
        const detail = err instanceof Error && err.message
          ? err.message
          : siteText('Unable to render Mermaid diagram.')
        applyCardError(record, siteText('Could not render diagram: {reason}').replace('{reason}', () => detail))
      }
    }
  }

  const fontTimeoutMs = options?.fontTimeoutMs ?? DEFAULT_FONT_TIMEOUT_MS
  fontTimerId = setTimeout(renderAllCards, fontTimeoutMs)
  window.addEventListener('beforeprint', renderAllCards)

  const waitForFonts = options?.waitForFonts ?? (() => defaultWaitForFonts(readComputedFontStacks(records[0]?.cardEl)))
  Promise.resolve()
    .then(() => waitForFonts())
    .then(renderAllCards, renderAllCards)

  return () => {
    if (disposed)
      return
    disposed = true
    clearFontTimer()
    window.removeEventListener('beforeprint', renderAllCards)
    for (const record of records) {
      record.unbindListeners()
      resetCopyButton(record.copySlot)
      record.cardEl.removeAttribute('data-lm-mermaid-bound')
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
