import type { PDFDocumentProxy, RenderTask } from 'pdfjs-dist/types/src/display/api'
import type { JSX } from 'solid-js'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import ZoomIn from 'lucide-solid/icons/zoom-in'
import ZoomOut from 'lucide-solid/icons/zoom-out'
import { getDocument, PDFWorker } from 'pdfjs-dist'
import { createEffect, createSignal, onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { createPdfWorker } from '~/lib/pdfWorkerClient'
import {
  artifactActionOutline,
  artifactPdfCanvas,
  artifactPdfStage,
  artifactStack,
  artifactToolbar,
  artifactToolbarMeta,
} from './artifacts.css'

const MIN_PDF_SCALE = 0.5
const MAX_PDF_SCALE = 3
const PDF_SCALE_STEP = 0.25

function isCancelledError(err: unknown): boolean {
  return typeof err === 'object'
    && err !== null
    && 'name' in err
    && (err as { name?: unknown }).name === 'RenderingCancelledException'
}

export interface ArtifactPdfSurfaceProps {
  bytes: Uint8Array
  title: string
  visible: boolean
}

export function ArtifactPdfSurface(props: ArtifactPdfSurfaceProps): JSX.Element {
  const [canvasEl, setCanvasEl] = createSignal<HTMLCanvasElement>()
  const [pdfDoc, setPdfDoc] = createSignal<PDFDocumentProxy>()
  const [pageNumber, setPageNumber] = createSignal(1)
  const [numPages, setNumPages] = createSignal(0)
  const [scale, setScale] = createSignal(1)
  const [loading, setLoading] = createSignal(true)
  const [error, setError] = createSignal('')

  // Shared across page, zoom, and bytes changes for this <canvas>. Cleared ONLY
  // in the render task's own finally block after task.promise settles so rapid
  // sequential updates never overlap two page.render() calls on the same canvas.
  let activeRenderTask: RenderTask | null = null
  let renderGeneration = 0

  createEffect(() => {
    const bytes = props.bytes
    const visible = props.visible
    setPdfDoc(undefined)
    setPageNumber(1)
    setNumPages(0)
    setError('')
    setLoading(visible)
    if (!visible)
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
      // worker never detaches the caller's bytes (used by Download original).
      loadingTask = getDocument({
        data: bytes.slice(),
        worker: pdfWorker,
        isEvalSupported: false,
        enableXfa: false,
        useWorkerFetch: false,
      })
    }
    catch {
      worker?.terminate()
      setLoading(false)
      setError('The PDF preview is unavailable on this surface.')
      return
    }

    void loadingTask.promise.then((doc) => {
      if (disposed) {
        void doc.destroy().catch(() => {})
        return
      }
      loadedDoc = doc
      setNumPages(doc.numPages)
      setPageNumber(1)
      setPdfDoc(doc)
      setLoading(false)
    }).catch((err: unknown) => {
      if (disposed)
        return
      const name = typeof err === 'object' && err !== null && 'name' in err
        ? String((err as { name?: unknown }).name)
        : ''
      setLoading(false)
      setError(name === 'PasswordException'
        ? 'Encrypted PDF files cannot be previewed. Use Download original to open it locally.'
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
        await taskToDestroy?.destroy().catch(() => {})
        await docToDestroy?.destroy().catch(() => {})
        workerToDestroy?.destroy()
        rawWorker?.terminate()
      })()
    })
  })

  createEffect(() => {
    const doc = pdfDoc()
    const canvas = canvasEl()
    const pageNum = pageNumber()
    const currentScale = scale()
    if (!props.visible || !doc || !canvas || pageNum < 1 || pageNum > doc.numPages)
      return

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

      const viewport = page.getViewport({ scale: currentScale })
      const dpr = Math.min(globalThis.devicePixelRatio || 1, 2)
      canvas.width = Math.max(1, Math.floor(viewport.width * dpr))
      canvas.height = Math.max(1, Math.floor(viewport.height * dpr))
      canvas.style.width = `${viewport.width}px`
      canvas.style.height = `${viewport.height}px`

      const task = page.render({
        canvas,
        viewport,
        ...(dpr !== 1
          ? {
              transform: [dpr, 0, 0, dpr, 0, 0],
            }
          : {}),
      })
      activeRenderTask = task
      try {
        await task.promise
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
  const zoomOut = () => setScale(current => Math.max(MIN_PDF_SCALE, Math.round((current - PDF_SCALE_STEP) * 100) / 100))
  const zoomIn = () => setScale(current => Math.min(MAX_PDF_SCALE, Math.round((current + PDF_SCALE_STEP) * 100) / 100))
  const resetZoom = () => setScale(1)

  return (
    <div class={artifactStack}>
      <Show when={numPages() > 0 && !error()}>
        <div class={artifactToolbar} role="toolbar" aria-label="PDF controls">
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Previous page"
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
            aria-label="Next page"
            disabled={pageNumber() >= numPages()}
            onClick={goNext}
          >
            <span>Next</span>
            <Icon icon={ChevronRight} size="xs" aria-hidden="true" />
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Zoom out"
            disabled={scale() <= MIN_PDF_SCALE}
            onClick={zoomOut}
          >
            <Icon icon={ZoomOut} size="xs" aria-hidden="true" />
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Reset zoom"
            onClick={resetZoom}
          >
            {`${Math.round(scale() * 100)}%`}
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            aria-label="Zoom in"
            disabled={scale() >= MAX_PDF_SCALE}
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
        <div class={artifactPdfStage}>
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
