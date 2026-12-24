import type { PanZoomController } from '../components/common/panZoomController'
import type { Size2D } from '../components/common/panZoomMath'
import { richCard } from '../../../contracts/design-tokens.json'
import { createPanZoomController, PANZOOM_EXCLUDE_CLASS } from '../components/common/panZoomController'
import { zoomLabel } from '../components/common/panZoomMath'
import { classifySiteDiagramHref } from '../lib/mermaidSanitizeCore'
import { downloadResolvedSvgBlob } from '../lib/mermaidSvgExport'
import { MERMAID_CARD_ICONS } from './mermaidIcons'
import { siteText } from './siteText'

export interface PanZoomDialogOpenInput {
  cardEl: HTMLElement
  source: string
  svgMarkup: string
  naturalSize: Size2D | null
  triggerButton: HTMLButtonElement
}

export interface PanZoomDialogCopyControl {
  copy: (text: string, isStale: () => boolean) => void
  reset: () => void
}

export interface PanZoomDialogDeps {
  isDisposed: () => boolean
  createCopyControl: (button: HTMLButtonElement) => PanZoomDialogCopyControl
}

export interface SharedDialogHandles {
  open: (input: PanZoomDialogOpenInput) => void
  destroy: () => void
}

interface ActiveDialogSession {
  controller: PanZoomController
  triggerButton: HTMLButtonElement
  cardEl: HTMLElement
  source: string
  svgMarkup: string
  skipFocusRestore: boolean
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

/**
 * Create the shared native `<dialog>` PanZoom viewer used when expanding any
 * Mermaid card on a documentation page.
 */
export function createPanZoomDialog(deps: PanZoomDialogDeps): SharedDialogHandles {
  const dialogEl = document.createElement('dialog')
  dialogEl.className = 'lm-panzoom-dialog'
  dialogEl.setAttribute('aria-label', siteText('Mermaid diagram'))

  const frameEl = document.createElement('div')
  frameEl.className = 'lm-panzoom-dialog-frame'

  const headerEl = document.createElement('div')
  headerEl.className = 'lm-panzoom-dialog-header'

  const titleEl = document.createElement('span')
  titleEl.className = 'lm-panzoom-dialog-title'
  titleEl.textContent = siteText('Mermaid diagram')

  const closeBtn = createToolbarButton(
    'lm-panzoom-dialog-close',
    siteText('Close'),
    MERMAID_CARD_ICONS.close,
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
  toolbarEl.setAttribute('aria-label', siteText('Zoom controls'))

  const zoomOutBtn = createToolbarButton('lm-panzoom-toolbar-btn', siteText('Zoom Out'), MERMAID_CARD_ICONS.zoomOut, 'data-lm-panzoom-out')
  const labelEl = document.createElement('span')
  labelEl.className = 'lm-panzoom-label'
  labelEl.setAttribute('data-lm-panzoom-label', '')
  labelEl.textContent = siteText('Fit')
  const zoomInBtn = createToolbarButton('lm-panzoom-toolbar-btn', siteText('Zoom In'), MERMAID_CARD_ICONS.zoomIn, 'data-lm-panzoom-in')
  const fitBtn = createToolbarButton('lm-panzoom-toolbar-btn', siteText('Fit to View'), MERMAID_CARD_ICONS.fit, 'data-lm-panzoom-fit')
  const actualBtn = createToolbarButton('lm-panzoom-toolbar-text-btn', siteText('Actual Size (100%)'), '100%', 'data-lm-panzoom-actual')

  const dividerEl = document.createElement('span')
  dividerEl.className = 'lm-panzoom-divider'
  dividerEl.setAttribute('aria-hidden', 'true')

  const copyBtn = createToolbarButton('lm-panzoom-toolbar-btn', siteText('Copy Source'), MERMAID_CARD_ICONS.copy, 'data-lm-panzoom-copy')
  const downloadBtn = createToolbarButton('lm-panzoom-toolbar-btn', siteText('Download SVG'), MERMAID_CARD_ICONS.download, 'data-lm-panzoom-download')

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

  const copyControl = deps.createCopyControl(copyBtn)
  let activeSession: ActiveDialogSession | null = null

  const updateZoomLabel = () => {
    if (!activeSession)
      return
    labelEl.textContent = zoomLabel(
      activeSession.controller.getZoom(),
      activeSession.controller.getFitScale(),
      activeSession.controller.getZoomRange(),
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
    copyControl.reset()
    surfaceEl.innerHTML = ''
    if (opts.restoreFocus && !expectedSession.skipFocusRestore && expectedSession.triggerButton.isConnected)
      expectedSession.triggerButton.focus()
  }

  /**
   * Close `dialogEl` using native `close()` when supported (returning `true` if
   * a native `close` event will follow), or clear the `open` attribute directly.
   */
  const closeDialogElement = (): boolean => {
    if (typeof dialogEl.close === 'function') {
      if (dialogEl.open) {
        dialogEl.close()
        return true
      }
      return false
    }
    dialogEl.removeAttribute('open')
    return false
  }

  const closeDialog = () => {
    if (!closeDialogElement())
      teardownActiveSession(activeSession, { restoreFocus: true })
  }

  const bindZoomButton = (
    button: HTMLButtonElement,
    apply: (controller: PanZoomController) => void,
  ) => {
    button.addEventListener('click', () => {
      if (!activeSession)
        return
      apply(activeSession.controller)
      updateZoomLabel()
    })
  }

  // Persistent `close` listener (never `{ once: true }`). Ignores stale async
  // `close` events that arrive after a rapid reopen while `dialogEl.open` is true.
  dialogEl.addEventListener('close', () => {
    if (dialogEl.open)
      return
    teardownActiveSession(activeSession, { restoreFocus: true })
  })

  closeBtn.addEventListener('click', () => closeDialog())

  bindZoomButton(zoomOutBtn, controller => controller.zoomOut())
  bindZoomButton(zoomInBtn, controller => controller.zoomIn())
  bindZoomButton(fitBtn, controller => controller.setZoom('fit', { forceRefit: true }))
  bindZoomButton(actualBtn, controller => controller.setZoom('actual'))

  copyBtn.addEventListener('click', () => {
    const session = activeSession
    if (!session)
      return
    copyControl.copy(session.source, () => deps.isDisposed() || activeSession !== session)
  })

  downloadBtn.addEventListener('click', () => {
    if (!activeSession)
      return
    downloadResolvedSvgBlob({
      svgEl: surfaceEl.querySelector<SVGSVGElement>('svg'),
      svgMarkup: activeSession.svgMarkup,
      hostParent: activeSession.cardEl,
    })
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
    if (classifySiteDiagramHref(href)?.kind !== 'site')
      return
    activeSession.skipFocusRestore = true
    closeDialog()
  })

  const open = (input: PanZoomDialogOpenInput) => {
    if (deps.isDisposed())
      return
    const { svgMarkup, naturalSize } = input

    teardownActiveSession(activeSession, { restoreFocus: false })

    surfaceEl.innerHTML = svgMarkup
    const svgEl = surfaceEl.querySelector<SVGSVGElement>('svg')
    if (svgEl) {
      svgEl.setAttribute('data-selectable-svg', '')
      if (naturalSize) {
        svgEl.style.width = `${naturalSize.w}px`
        svgEl.style.height = `${naturalSize.h}px`
      }
    }

    // Open the modal dialog BEFORE instantiating PanZoom so the viewport has
    // non-zero layout dimensions for initial fit-scale calculation.
    if (typeof dialogEl.showModal === 'function') {
      if (dialogEl.open) {
        let isModal: boolean
        try {
          isModal = dialogEl.matches(':modal')
        }
        catch {
          // jsdom does not implement `:modal`; treat an already-open stubbed dialog as modal.
          isModal = true
        }
        if (!isModal)
          closeDialogElement()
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
        top: richCard.floatingToolbarClearancePx,
        right: 16,
        bottom: 16,
        left: 16,
      },
      allowTextSelection: true,
      initialZoom: 'fit',
      contentSize: naturalSize,
      onZoomChange: () => updateZoomLabel(),
      onFitScaleChange: () => updateZoomLabel(),
    })

    activeSession = {
      controller,
      triggerButton: input.triggerButton,
      cardEl: input.cardEl,
      source: input.source,
      svgMarkup,
      skipFocusRestore: false,
    }
    updateZoomLabel()
  }

  const destroy = () => {
    teardownActiveSession(activeSession, { restoreFocus: false })
    closeDialogElement()
    dialogEl.remove()
  }

  return {
    open,
    destroy,
  }
}
