import type { PDFDocumentProxy, RenderTask } from 'pdfjs-dist/types/src/display/api'
import type { JSX } from 'solid-js'
import type { ArtifactPdfViewState, ArtifactScrollPosition } from './artifactViewState'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import ZoomIn from 'lucide-solid/icons/zoom-in'
import ZoomOut from 'lucide-solid/icons/zoom-out'
import { getDocument, PDFWorker } from 'pdfjs-dist'
import { createComputed, createEffect, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { createPdfWorker } from '~/lib/pdfWorkerClient'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { artifactPdfCanvas } from './ArtifactPdfSurface.css'
import {
  artifactActionOutline,
  artifactPdfStage,
  artifactStack,
  artifactToolbar,
  artifactToolbarMeta,
} from './artifacts.css'

const MIN_PDF_SCALE = 0.5
const MAX_PDF_SCALE = 3
const PDF_SCALE_STEP = 0.25
const PDF_SCROLL_KEYS = new Set([
  'ArrowDown',
  'ArrowUp',
  'ArrowLeft',
  'ArrowRight',
  'PageDown',
  'PageUp',
  'Home',
  'End',
  ' ',
])
// Keep each PDF page canvas backing store within WebKit's safe single-canvas
// limit (iOS Safari rejects or drops canvases over 16,777,216 pixels or 8192 px
// per axis) while preserving CSS layout size at high zoom.
const MAX_PDF_CANVAS_DIMENSION_PX = 8192
const MAX_PDF_CANVAS_PIXELS = 16_000_000

function computePdfRenderDpr(viewportWidth: number, viewportHeight: number, devicePixelRatio: number): number {
  const baseDpr = Number.isFinite(devicePixelRatio) && devicePixelRatio > 0
    ? Math.min(devicePixelRatio, 2)
    : 1
  if (!Number.isFinite(viewportWidth) || !Number.isFinite(viewportHeight) || viewportWidth <= 0 || viewportHeight <= 0)
    return baseDpr
  const maxByDim = MAX_PDF_CANVAS_DIMENSION_PX / Math.max(viewportWidth, viewportHeight)
  const maxByArea = Math.sqrt(MAX_PDF_CANVAS_PIXELS / viewportWidth / viewportHeight)
  const capped = Math.min(baseDpr, maxByDim, maxByArea)
  return Number.isFinite(capped) && capped > 0
    ? capped
    : baseDpr
}

function isCancelledError(err: unknown): boolean {
  return typeof err === 'object'
    && err !== null
    && 'name' in err
    && (err as { name?: unknown }).name === 'RenderingCancelledException'
}

// pdfjs-dist 6 removed PDFDocumentProxy.destroy(). It was an alias of
// PDFDocumentLoadingTask.destroy(), which aborts an in-flight load and tears
// the document down. destroy() sets `destroyed` synchronously, so a document
// that resolves after disposal and effect cleanup can both call this safely.
async function destroyPdfLoadingTask(task: ReturnType<typeof getDocument> | undefined): Promise<void> {
  if (task === undefined || task.destroyed)
    return
  await task.destroy().catch(() => {})
}

export interface ArtifactPdfSurfaceProps {
  bytes: Uint8Array
  title: string
  visible: boolean
  view?: { pdf: ArtifactPdfViewState } | undefined
}

export function ArtifactPdfSurface(props: ArtifactPdfSurfaceProps): JSX.Element {
  const initialPdf = untrack(() => props.view?.pdf)
  const [stageEl, setStageEl] = createSignal<HTMLDivElement>()
  const [stageWidth, setStageWidth] = createSignal(0)
  const [canvasEl, setCanvasEl] = createSignal<HTMLCanvasElement>()
  const [pdfDoc, setPdfDoc] = createSignal<PDFDocumentProxy>()
  const [pageNumber, setPageNumber] = createSignal(initialPdf?.pageNumber ?? 1)
  const [numPages, setNumPages] = createSignal(0)
  const [scale, setScale] = createSignal(initialPdf?.scale ?? 1)
  const [fitMode, setFitMode] = createSignal(initialPdf?.fitMode ?? false)
  const [pageBaseWidth, setPageBaseWidth] = createSignal(0)
  const [loading, setLoading] = createSignal(true)
  const [error, setError] = createSignal('')

  createEffect(() => {
    const stage = stageEl()
    if (!stage)
      return
    const updateWidth = () => {
      const next = Math.max(0, stage.clientWidth - 32)
      if (next > 0)
        setStageWidth(next)
    }
    updateWidth()
    const observer = createRafResizeObserver(() => updateWidth())
    observer?.observe(stage)
    onCleanup(() => observer?.disconnect())
  })

  const effectiveScale = () => {
    if (fitMode() && pageBaseWidth() > 0 && stageWidth() > 0) {
      const raw = stageWidth() / pageBaseWidth()
      return Math.min(MAX_PDF_SCALE, Math.max(MIN_PDF_SCALE, Math.round(raw * 100) / 100))
    }
    return scale()
  }

  // Shared across page, zoom, and bytes changes for this <canvas>. Cleared ONLY
  // in the render task's own finally block after task.promise settles so rapid
  // sequential updates never overlap two page.render() calls on the same canvas.
  let activeRenderTask: RenderTask | null = null
  let renderGeneration = 0

  const [activated, setActivated] = createSignal(false)
  let savedStageScroll: ArtifactScrollPosition | undefined = initialPdf?.scroll
    ? { ...initialPdf.scroll }
    : undefined
  let pendingStageScroll: ArtifactScrollPosition | undefined = savedStageScroll
    ? { ...savedStageScroll }
    : undefined
  let beforeStageInput: ArtifactScrollPosition | undefined
  let lastRendered: {
    doc: PDFDocumentProxy
    canvas: HTMLCanvasElement
    pageNum: number
    scale: number
    dpr: number
  } | undefined

  const captureStage = (stage: HTMLElement, view: ArtifactPdfViewState | undefined) => {
    if (!canvasEl()?.style.width)
      return
    const current = { top: stage.scrollTop, left: stage.scrollLeft }
    if (pendingStageScroll) {
      // The unpainted canvas can already have clamped either axis. Only
      // replace the offsets that moved after the reader's input.
      if (!beforeStageInput)
        return
      pendingStageScroll = {
        top: current.top === beforeStageInput.top
          ? pendingStageScroll.top
          : current.top,
        left: current.left === beforeStageInput.left
          ? pendingStageScroll.left
          : current.left,
      }
      beforeStageInput = current
    }
    savedStageScroll = pendingStageScroll ?? current
    if (view)
      view.scroll = savedStageScroll
  }

  const noteStageScrollInput = () => {
    const stage = stageEl()
    if (props.visible && pendingStageScroll && stage)
      beforeStageInput ??= { top: stage.scrollTop, left: stage.scrollLeft }
  }

  createComputed(on([
    () => props.bytes,
    () => props.visible,
    () => props.view?.pdf,
  ], ([, visible], previous) => {
    const stage = stageEl()
    if (stage && previous?.[1])
      captureStage(stage, previous[2])
    if (!visible)
      beforeStageInput = undefined
  }))

  createEffect(() => {
    const view = props.view
    if (!view || !pdfDoc() || numPages() <= 0)
      return
    view.pdf.pageNumber = pageNumber()
    view.pdf.scale = scale()
    view.pdf.fitMode = fitMode()
  })

  createEffect(() => {
    if (props.visible) {
      setActivated(true)
      const stage = stageEl()
      if (stage && savedStageScroll && !pendingStageScroll) {
        stage.scrollTop = savedStageScroll.top
        stage.scrollLeft = savedStageScroll.left
      }
    }
  })

  createEffect(() => {
    const bytes = props.bytes
    const active = activated()
    const persisted = props.view?.pdf
    const hadPainted = untrack(numPages) > 0
    savedStageScroll = persisted?.scroll
    pendingStageScroll = savedStageScroll
    beforeStageInput = undefined
    lastRendered = undefined
    const stage = untrack(stageEl)
    if (stage && !savedStageScroll) {
      stage.scrollTop = 0
      stage.scrollLeft = 0
    }
    setPdfDoc(undefined)
    setPageNumber(persisted?.pageNumber ?? 1)
    setScale(persisted?.scale ?? 1)
    setFitMode(persisted?.fitMode ?? false)
    setError('')
    // Keep the previously painted canvas and toolbar visible across in-place
    // revision reloads so the PDF surface does not flash a loading placeholder.
    if (!hadPainted || !active) {
      setNumPages(0)
      setLoading(active)
    }
    if (!active)
      return

    let disposed = false
    let loadedDoc: PDFDocumentProxy | undefined
    let worker: Worker | undefined
    let pdfWorker: PDFWorker | undefined
    let loadingTask: ReturnType<typeof getDocument> | undefined

    try {
      worker = createPdfWorker()
      pdfWorker = PDFWorker.create({ port: worker })
      // Pass a defensive copy so PDF.js transferring the ArrayBuffer to the
      // worker never detaches the caller's bytes (used by Download Original).
      loadingTask = getDocument({
        data: bytes.slice(),
        worker: pdfWorker,
        enableXfa: false,
        useWorkerFetch: false,
      })
    }
    catch {
      worker?.terminate()
      setNumPages(0)
      setLoading(false)
      setError('The PDF preview is unavailable here.')
      return
    }

    void loadingTask.promise.then((doc) => {
      if (disposed) {
        void destroyPdfLoadingTask(doc.loadingTask)
        return
      }
      loadedDoc = doc
      setNumPages(doc.numPages)
      // The retained toolbar can change the page while this document loads.
      setPageNumber(current => Math.min(Math.max(1, current), Math.max(1, doc.numPages)))
      setPdfDoc(doc)
      setLoading(false)
    }).catch((err: unknown) => {
      if (disposed)
        return
      const name = typeof err === 'object' && err !== null && 'name' in err
        ? String((err as { name?: unknown }).name)
        : ''
      setNumPages(0)
      setLoading(false)
      setError(name === 'PasswordException'
        ? 'LeapMux cannot preview an encrypted PDF file. Choose Download Original to open it on this computer.'
        : 'The PDF file could not be rendered.')
    })

    onCleanup(() => {
      disposed = true
      renderGeneration++
      const pendingRender = activeRenderTask
      if (pendingRender !== null)
        pendingRender.cancel()
      const taskToDestroy = loadingTask
      const docToDestroy = loadedDoc
      const workerToDestroy = pdfWorker
      const rawWorker = worker
      void (async () => {
        if (pendingRender !== null)
          await pendingRender.promise.catch(() => {})
        await destroyPdfLoadingTask(taskToDestroy)
        await destroyPdfLoadingTask(docToDestroy?.loadingTask)
        workerToDestroy?.destroy()
        rawWorker?.terminate()
      })()
    })
  })

  createEffect(() => {
    const doc = pdfDoc()
    const canvas = canvasEl()
    const pageNum = pageNumber()
    const currentScale = effectiveScale()
    if (!props.visible || !doc || !canvas || pageNum < 1 || pageNum > doc.numPages)
      return
    const dpr = Math.min(globalThis.devicePixelRatio || 1, 2)
    if (lastRendered
      && lastRendered.doc === doc
      && lastRendered.canvas === canvas
      && lastRendered.pageNum === pageNum
      && lastRendered.scale === currentScale
      && lastRendered.dpr === dpr) {
      return
    }

    const gen = ++renderGeneration

    const drainActiveRender = async (): Promise<boolean> => {
      for (let prev = activeRenderTask; prev !== null; prev = activeRenderTask) {
        prev.cancel()
        await prev.promise.catch(() => {})
        if (gen !== renderGeneration)
          return false
      }
      return true
    }

    const renderPage = async () => {
      if (!await drainActiveRender())
        return

      const page = await doc.getPage(pageNum)
      if (gen !== renderGeneration)
        return

      if (!await drainActiveRender())
        return

      const baseViewport = page.getViewport({ scale: 1 })
      if (baseViewport.width > 0)
        setPageBaseWidth(baseViewport.width)
      if (gen !== renderGeneration)
        return

      const viewport = page.getViewport({ scale: currentScale })
      const renderDpr = computePdfRenderDpr(viewport.width, viewport.height, globalThis.devicePixelRatio || 1)
      const stage = untrack(stageEl)
      // A scroll event may still be queued when the new canvas commits.
      if (stage && beforeStageInput)
        captureStage(stage, props.view?.pdf)
      lastRendered = undefined
      canvas.width = Math.max(1, Math.floor(viewport.width * renderDpr))
      canvas.height = Math.max(1, Math.floor(viewport.height * renderDpr))
      canvas.style.width = `${viewport.width}px`
      canvas.style.height = `${viewport.height}px`
      beforeStageInput = undefined

      const task = page.render({
        canvas,
        viewport,
        ...(Math.abs(renderDpr - 1) > 1e-6
          ? {
              transform: [renderDpr, 0, 0, renderDpr, 0, 0],
            }
          : {}),
      })
      activeRenderTask = task
      try {
        await task.promise
        if (gen === renderGeneration) {
          if (stage && pendingStageScroll) {
            // A superseded canvas may shrink the stage before painting. Only
            // the completed render can commit the clamped scroll position.
            if (beforeStageInput)
              captureStage(stage, props.view?.pdf)
            stage.scrollTop = pendingStageScroll.top
            stage.scrollLeft = pendingStageScroll.left
            pendingStageScroll = undefined
            beforeStageInput = undefined
            captureStage(stage, props.view?.pdf)
          }
          lastRendered = {
            doc,
            canvas,
            pageNum,
            scale: currentScale,
            dpr,
          }
        }
      }
      catch (err: unknown) {
        if (gen === renderGeneration && !isCancelledError(err))
          setError('The PDF page could not be rendered.')
      }
      finally {
        if (activeRenderTask === task)
          activeRenderTask = null
      }
    }

    void renderPage().catch((err: unknown) => {
      if (gen === renderGeneration && !isCancelledError(err))
        setError('The PDF page could not be rendered.')
    })

    onCleanup(() => {
      renderGeneration++
      activeRenderTask?.cancel()
    })
  })

  const goPrev = () => setPageNumber(current => Math.max(1, current - 1))
  const goNext = () => setPageNumber(current => Math.min(numPages(), current + 1))
  const zoomOut = () => {
    const next = Math.max(MIN_PDF_SCALE, Math.round((effectiveScale() - PDF_SCALE_STEP) * 100) / 100)
    setFitMode(false)
    setScale(next)
  }
  const zoomIn = () => {
    const next = Math.min(MAX_PDF_SCALE, Math.round((effectiveScale() + PDF_SCALE_STEP) * 100) / 100)
    setFitMode(false)
    setScale(next)
  }
  const resetZoom = () => {
    setFitMode(false)
    setScale(1)
  }
  const fitToWidth = () => {
    setFitMode(true)
  }

  return (
    <div class={artifactStack}>
      <Show when={numPages() > 0 && !error()}>
        <div class={artifactToolbar} role="toolbar" aria-label="PDF controls">
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Previous Page"
            disabled={pageNumber() <= 1}
            onClick={goPrev}
          >
            <Icon icon={ChevronLeft} size="xs" aria-hidden="true" />
            <span>Prev</span>
          </button>
          <span class={artifactToolbarMeta} data-testid="pdf-page-indicator">
            {`Page ${pageNumber()} / ${numPages()}`}
          </span>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Next Page"
            disabled={pageNumber() >= numPages()}
            onClick={goNext}
          >
            <span>Next</span>
            <Icon icon={ChevronRight} size="xs" aria-hidden="true" />
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Zoom Out"
            disabled={effectiveScale() <= MIN_PDF_SCALE}
            onClick={zoomOut}
          >
            <Icon icon={ZoomOut} size="xs" aria-hidden="true" />
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Reset Zoom"
            onClick={resetZoom}
          >
            {`${Math.round(effectiveScale() * 100)}%`}
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Fit to Width"
            aria-pressed={fitMode()}
            onClick={fitToWidth}
          >
            Fit
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Zoom In"
            disabled={effectiveScale() >= MAX_PDF_SCALE}
            onClick={zoomIn}
          >
            <Icon icon={ZoomIn} size="xs" aria-hidden="true" />
          </button>
        </div>
      </Show>
      <Show when={loading() && !error()}>
        <p role="status">Loading PDF preview…</p>
      </Show>
      <Show when={error()}>
        {message => <p role="status">{message()}</p>}
      </Show>
      <Show when={!error()}>
        <div
          class={artifactPdfStage}
          ref={setStageEl}
          onWheel={noteStageScrollInput}
          onPointerDown={noteStageScrollInput}
          onTouchStart={noteStageScrollInput}
          onKeyDown={(event) => {
            if (PDF_SCROLL_KEYS.has(event.key))
              noteStageScrollInput()
          }}
          onScroll={(event) => {
            if (props.visible)
              captureStage(event.currentTarget, props.view?.pdf)
          }}
        >
          <canvas
            ref={setCanvasEl}
            class={artifactPdfCanvas}
            aria-label={`${props.title} page ${pageNumber()}`}
          />
        </div>
      </Show>
    </div>
  )
}
