import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactPdf } from './ArtifactPdf'
import { artifactFamilyViewState, artifactViewState } from './artifactViewState'

interface DeferredRender {
  pageNum: number
  scale: number
  canvas: HTMLCanvasElement
  transform?: number[] | undefined
  resolve: () => void
  reject: (err: unknown) => void
  cancelled: boolean
  settleCancelled: () => void
}

interface MockPdfLoadingTask {
  destroyed: boolean
  destroy: ReturnType<typeof vi.fn>
  promise: Promise<MockPdfDocument>
}

interface MockPdfDocument {
  numPages: number
  loadingTask: MockPdfLoadingTask
  getPage: ReturnType<typeof vi.fn>
}

const pdfMockState = vi.hoisted(() => ({
  getDocumentCalls: [] as Record<string, unknown>[],
  workersCreated: [] as { terminate: ReturnType<typeof vi.fn> }[],
  pdfWorkersCreated: [] as { destroy: ReturnType<typeof vi.fn>, port: unknown }[],
  docsCreated: [] as MockPdfDocument[],
  loadingTasksCreated: [] as MockPdfLoadingTask[],
  inFlightOnCanvas: new WeakMap<HTMLCanvasElement, number>(),
  overlapDetected: false,
  deferredRenders: [] as DeferredRender[],
  holdRenders: false,
  failWith: null as Error | null,
  numPages: 3,
  pageWidth: 400,
  pageHeight: 600,
}))

vi.mock('~/lib/pdfWorkerClient', () => ({
  createPdfWorker: () => {
    const worker = {
      terminate: vi.fn(),
    }
    pdfMockState.workersCreated.push(worker)
    return worker as unknown as Worker
  },
}))

vi.mock('pdfjs-dist', () => {
  class MockPDFWorker {
    static create(params?: { port?: unknown }) {
      return new MockPDFWorker(params)
    }

    port: unknown
    destroy = vi.fn()
    constructor(params?: { port?: unknown }) {
      this.port = params?.port
      pdfMockState.pdfWorkersCreated.push(this)
    }
  }

  const getDocument = vi.fn((params: Record<string, unknown>) => {
    pdfMockState.getDocumentCalls.push(params)
    // Simulate PDF.js transferring the input buffer to its worker thread.
    const data = params.data
    if (ArrayBuffer.isView(data)) {
      structuredClone(data, {
        transfer: [data.buffer],
      })
    }

    const loadingTask: MockPdfLoadingTask = {
      destroyed: false,
      destroy: vi.fn((): Promise<void> => {
        // pdfjs-dist sets this synchronously, before destroy() awaits teardown.
        loadingTask.destroyed = true
        return Promise.resolve()
      }),
      promise: pdfMockState.failWith
        ? Promise.reject(pdfMockState.failWith)
        : Promise.resolve().then((): MockPdfDocument => {
            const doc: MockPdfDocument = {
              numPages: pdfMockState.numPages,
              loadingTask,
              getPage: vi.fn(async (pageNum: number) => ({
                getViewport: ({ scale }: { scale: number }) => ({
                  width: pdfMockState.pageWidth * scale,
                  height: pdfMockState.pageHeight * scale,
                }),
                render: ({ canvas, viewport, transform }: { canvas: HTMLCanvasElement, viewport: { width: number }, transform?: number[] }) => {
                  const active = pdfMockState.inFlightOnCanvas.get(canvas) ?? 0
                  if (active > 0)
                    pdfMockState.overlapDetected = true
                  pdfMockState.inFlightOnCanvas.set(canvas, active + 1)

                  let resolve!: () => void
                  let reject!: (err: unknown) => void
                  const promise = new Promise<void>((res, rej) => {
                    resolve = res
                    reject = rej
                  })
                  let settled = false
                  const release = () => {
                    if (settled)
                      return
                    settled = true
                    const cur = pdfMockState.inFlightOnCanvas.get(canvas) ?? 1
                    pdfMockState.inFlightOnCanvas.set(canvas, Math.max(0, cur - 1))
                  }

                  const entry: DeferredRender = {
                    pageNum,
                    scale: viewport.width / pdfMockState.pageWidth,
                    canvas,
                    transform,
                    cancelled: false,
                    resolve: () => {
                      release()
                      resolve()
                    },
                    reject: (err: unknown) => {
                      release()
                      reject(err)
                    },
                    settleCancelled: () => {
                      release()
                      const err = new Error('Rendering cancelled')
                      err.name = 'RenderingCancelledException'
                      reject(err)
                    },
                  }
                  pdfMockState.deferredRenders.push(entry)

                  if (!pdfMockState.holdRenders)
                    queueMicrotask(() => entry.resolve())

                  return {
                    promise,
                    cancel: () => {
                      entry.cancelled = true
                      if (!pdfMockState.holdRenders)
                        queueMicrotask(() => entry.settleCancelled())
                    },
                  }
                },
              })),
            }
            pdfMockState.docsCreated.push(doc)
            return doc
          }),
    }
    pdfMockState.loadingTasksCreated.push(loadingTask)
    return loadingTask
  })

  return {
    PDFWorker: MockPDFWorker,
    getDocument,
  }
})

afterEach(() => {
  vi.restoreAllMocks()
  pdfMockState.getDocumentCalls = []
  pdfMockState.workersCreated = []
  pdfMockState.pdfWorkersCreated = []
  pdfMockState.docsCreated = []
  pdfMockState.loadingTasksCreated = []
  pdfMockState.inFlightOnCanvas = new WeakMap()
  pdfMockState.overlapDetected = false
  pdfMockState.deferredRenders = []
  pdfMockState.holdRenders = false
  pdfMockState.failWith = null
  pdfMockState.numPages = 3
  pdfMockState.pageWidth = 400
  pdfMockState.pageHeight = 600
})

describe('ArtifactPdf', () => {
  it('loads safely with hardened options, copies bytes before transfer, navigates pages, zooms, and cleans up', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(632)
    const callerBytes = new TextEncoder().encode('%PDF-1.7\nhello\n%%EOF\n')
    const snapshot = callerBytes.slice()

    const view = render(() => <ArtifactPdf bytes={callerBytes} title="Spec" visible />)

    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 1 / 3'), { timeout: 5000 })
    expect(pdfMockState.getDocumentCalls).toHaveLength(1)
    const call = pdfMockState.getDocumentCalls[0]!
    expect(call.enableXfa).toBe(false)
    expect(call.useWorkerFetch).toBe(false)
    expect(call.worker).toBe(pdfMockState.pdfWorkersCreated[0])
    expect(call.cMapUrl).toBeUndefined()
    expect(call.standardFontDataUrl).toBeUndefined()

    // Transferred buffer must be a defensive copy: PDF.js's transferred copy is
    // detached (byteLength === 0), while the caller's bytes remain intact.
    expect(ArrayBuffer.isView(call.data)).toBe(true)
    expect((call.data as Uint8Array).byteLength).toBe(0)
    expect((call.data as Uint8Array).buffer).not.toBe(callerBytes.buffer)
    expect(callerBytes.byteLength).toBe(snapshot.byteLength)
    expect(Array.from(callerBytes)).toEqual(Array.from(snapshot))

    // Bounds clamping and page navigation.
    const prevBtn = screen.getByRole('button', { name: 'Previous Page' })
    const nextBtn = screen.getByRole('button', { name: 'Next Page' })
    expect(prevBtn).toBeDisabled()
    expect(nextBtn).toBeEnabled()

    fireEvent.click(nextBtn)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 2 / 3'))
    expect(prevBtn).toBeEnabled()

    fireEvent.click(nextBtn)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 3 / 3'))
    expect(nextBtn).toBeDisabled()

    // Zoom controls (including Fit to width computing stageWidth / pageBaseWidth = 600 / 400 = 150%).
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('125%')
    const fitBtn = screen.getByRole('button', { name: 'Fit to Width' })
    expect(fitBtn).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(fitBtn)
    expect(fitBtn).toHaveAttribute('aria-pressed', 'true')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('150%'))
    await waitFor(() => expect(pdfMockState.deferredRenders.at(-1)?.scale).toBeCloseTo(1.5, 2))
    fireEvent.click(screen.getByRole('button', { name: 'Reset Zoom' }))
    expect(fitBtn).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('100%')
    fireEvent.click(screen.getByRole('button', { name: 'Zoom Out' }))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('75%')

    expect(pdfMockState.overlapDetected).toBe(false)

    // pdfjs-dist 6 tears a document down through its loading task. That task is
    // destroyed once, then the PDFWorker and the raw Worker.
    expect(pdfMockState.docsCreated[0]?.loadingTask).toBe(pdfMockState.loadingTasksCreated[0])
    view.unmount()
    await waitFor(() => {
      expect(pdfMockState.loadingTasksCreated[0]?.destroy).toHaveBeenCalledOnce()
      expect(pdfMockState.pdfWorkersCreated[0]?.destroy).toHaveBeenCalledOnce()
      expect(pdfMockState.workersCreated[0]?.terminate).toHaveBeenCalledOnce()
    })
  })

  it('destroys the loading task, PDF worker, and raw worker once when unmounted before the document resolves', async () => {
    const view = render(() => (
      <ArtifactPdf bytes={new TextEncoder().encode('%PDF-1.7\nearly\n%%EOF\n')} title="Early" visible />
    ))
    view.unmount()

    await waitFor(() => {
      expect(pdfMockState.loadingTasksCreated).toHaveLength(1)
      expect(pdfMockState.loadingTasksCreated[0]?.destroy).toHaveBeenCalledOnce()
      expect(pdfMockState.pdfWorkersCreated[0]?.destroy).toHaveBeenCalledOnce()
      expect(pdfMockState.workersCreated[0]?.terminate).toHaveBeenCalledOnce()
    })
  })

  it('serializes rapid chained page changes and revision byte switches without overlapping canvas renders', async () => {
    pdfMockState.holdRenders = true
    const [bytes, setBytes] = createSignal(new TextEncoder().encode('%PDF-1.7\nv1\n%%EOF\n'))

    render(() => <ArtifactPdf bytes={bytes()} title="Rapid" visible />)

    // Wait for page 1 render to start and hold in flight.
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(1))
    expect(pdfMockState.deferredRenders[0]?.pageNum).toBe(1)

    // Trigger page 1 -> page 2 -> page 3 before page 1 settles.
    const nextBtn = screen.getByRole('button', { name: 'Next Page' })
    fireEvent.click(nextBtn)
    fireEvent.click(nextBtn)
    expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 3 / 3')
    expect(pdfMockState.deferredRenders[0]?.cancelled).toBe(true)
    // Page 2 and page 3 MUST NOT start rendering while page 1 is still active on the canvas.
    expect(pdfMockState.deferredRenders).toHaveLength(1)

    // Settle page 1 cancellation -> only page 3 should start (page 2 was superseded).
    pdfMockState.deferredRenders[0]!.settleCancelled()
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(2))
    expect(pdfMockState.deferredRenders[1]?.pageNum).toBe(3)
    expect(pdfMockState.overlapDetected).toBe(false)

    // Now switch bytes (new revision) while page 3 is still in flight on the same canvas.
    setBytes(new TextEncoder().encode('%PDF-1.7\nv2\n%%EOF\n'))
    await waitFor(() => expect(pdfMockState.docsCreated).toHaveLength(2))
    expect(pdfMockState.deferredRenders[1]?.cancelled).toBe(true)
    // Revision 2's page 1 must wait until revision 1's page 3 settles.
    expect(pdfMockState.deferredRenders).toHaveLength(2)

    pdfMockState.deferredRenders[1]!.settleCancelled()
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(3))
    expect(pdfMockState.deferredRenders[2]?.pageNum).toBe(1)
    pdfMockState.deferredRenders[2]!.resolve()
    expect(pdfMockState.overlapDetected).toBe(false)
  })

  it('shows accessible error status for corrupt and password-protected PDFs', async () => {
    pdfMockState.failWith = new Error('Invalid PDF structure')
    const first = render(() => <ArtifactPdf bytes={new Uint8Array([1, 2, 3])} title="Corrupt" visible />)
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('The PDF file could not be rendered.'))
    first.unmount()

    const pwdErr = new Error('Password required')
    pwdErr.name = 'PasswordException'
    pdfMockState.failWith = pwdErr
    render(() => <ArtifactPdf bytes={new Uint8Array([1, 2, 3])} title="Locked" visible />)
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('LeapMux cannot preview an encrypted PDF file'))
  })

  it('preserves page, zoom, stage scroll, and loaded document across tab visibility toggles without reparsing', async () => {
    const [visible, setVisible] = createSignal(true)
    const [bytes, setBytes] = createSignal(new TextEncoder().encode('%PDF-1.7\nkeep-alive\n%%EOF\n'))
    const view = render(() => <ArtifactPdf bytes={bytes()} title="Manual" visible={visible()} />)

    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 1 / 3'))
    fireEvent.click(screen.getByRole('button', { name: 'Next Page' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 2 / 3'))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('125%')
    expect(pdfMockState.getDocumentCalls).toHaveLength(1)

    const canvas = screen.getByLabelText('Manual page 2')
    await waitFor(() => expect(canvas.style.width).toBe('500px'))
    const stage = canvas.parentElement!
    stage.scrollTop = 180
    stage.scrollLeft = 45
    fireEvent.scroll(stage)

    const getPageCallsBeforeHide = pdfMockState.docsCreated[0]!.getPage.mock.calls.length

    // Hide and show again: must keep page 2, 125% zoom, stage scroll, same document, and avoid redundant page renders.
    setVisible(false)
    stage.scrollTop = 0
    stage.scrollLeft = 0
    setVisible(true)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 2 / 3'))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('125%')
    expect(stage.scrollTop).toBe(180)
    expect(stage.scrollLeft).toBe(45)
    expect(pdfMockState.getDocumentCalls).toHaveLength(1)
    expect(pdfMockState.docsCreated[0]!.getPage).toHaveBeenCalledTimes(getPageCallsBeforeHide)
    expect(pdfMockState.workersCreated[0]?.terminate).not.toHaveBeenCalled()

    // Switching bytes immediately resets DOM stage scroll and saved scroll so a new PDF revision starts at top-left.
    setBytes(new TextEncoder().encode('%PDF-1.7\nrevision-two\n%%EOF\n'))
    await waitFor(() => expect(pdfMockState.getDocumentCalls).toHaveLength(2))
    expect(stage.scrollTop).toBe(0)
    expect(stage.scrollLeft).toBe(0)
    setVisible(false)
    setVisible(true)
    expect(stage.scrollTop).toBe(0)
    expect(stage.scrollLeft).toBe(0)

    view.unmount()
    await waitFor(() => expect(pdfMockState.workersCreated[1]?.terminate).toHaveBeenCalledOnce())
  })

  it('caps the canvas backing store for large high-DPI pages while keeping CSS layout size', async () => {
    const originalDpr = globalThis.devicePixelRatio
    Object.defineProperty(globalThis, 'devicePixelRatio', { value: 2, configurable: true })
    pdfMockState.pageWidth = 2000
    pdfMockState.pageHeight = 3000
    try {
      const bytes = new TextEncoder().encode('%PDF-1.7\nlarge-sheet\n%%EOF\n')
      render(() => <ArtifactPdf bytes={bytes} title="Large Sheet" visible />)
      await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(1))

      // Step zoom up to 3x (6000x9000 CSS px; uncapped at 2x DPR would allocate 12000x18000 = 216 MP).
      const zoomInBtn = screen.getByRole('button', { name: 'Zoom In' })
      for (let i = 0; i < 8; i++)
        fireEvent.click(zoomInBtn)
      expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('300%')

      await waitFor(() => expect(pdfMockState.deferredRenders.at(-1)?.scale).toBeCloseTo(3, 2))
      const last = pdfMockState.deferredRenders.at(-1)!
      expect(last.canvas.style.width).toBe('6000px')
      expect(last.canvas.style.height).toBe('9000px')
      expect(last.canvas.width).toBeLessThanOrEqual(8192)
      expect(last.canvas.height).toBeLessThanOrEqual(8192)
      expect(last.canvas.width * last.canvas.height).toBeLessThanOrEqual(16_000_000)
      expect(last.transform?.[0]).toBeLessThan(1)
      expect(last.transform?.[0]).toBeCloseTo(last.canvas.width / 6000, 2)
    }
    finally {
      Object.defineProperty(globalThis, 'devicePixelRatio', { value: originalDpr, configurable: true })
    }
  })

  it('uses visibility hidden instead of display none and persists per-revision PDF reading state in artifactViewState', async () => {
    const rev1View = artifactViewState('pdf-worker', 'pdf-rev-1')
    const rev2View = artifactViewState('pdf-worker', 'pdf-rev-2')
    const rev1Bytes = new TextEncoder().encode('%PDF-1.7\nrev-1\n%%EOF\n')
    const rev2Bytes = new TextEncoder().encode('%PDF-1.7\nrev-2\n%%EOF\n')

    const [visible, setVisible] = createSignal(true)
    const first = render(() => <ArtifactPdf bytes={rev1Bytes} title="Spec v1" visible={visible()} view={rev1View} />)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 1 / 3'))

    // Hiding uses visibility: hidden + inert rather than display: none.
    const stageWrapper = screen.getByLabelText('Spec v1 page 1').parentElement!.parentElement!.parentElement!
    setVisible(false)
    expect(stageWrapper.style.display).toBe('contents')
    expect(stageWrapper.style.visibility).toBe('hidden')
    expect(stageWrapper.hasAttribute('inert')).toBe(true)
    setVisible(true)
    expect(stageWrapper.style.visibility).toBe('')
    expect(stageWrapper.hasAttribute('inert')).toBe(false)

    // Advance page, zoom, and scroll rev-1, then unmount (simulating a revision switch to rev-2).
    fireEvent.click(screen.getByRole('button', { name: 'Next Page' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    const canvas1 = screen.getByLabelText('Spec v1 page 2')
    await waitFor(() => expect(canvas1.style.width).toBe('500px'))
    const stage1 = canvas1.parentElement!
    stage1.scrollTop = 220
    stage1.scrollLeft = 35
    fireEvent.scroll(stage1)
    first.unmount()

    // Mounting rev-2 starts cleanly at page 1, 100%, top-left.
    const second = render(() => <ArtifactPdf bytes={rev2Bytes} title="Spec v2" visible view={rev2View} />)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 1 / 3'))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('100%')
    second.unmount()

    // Returning to rev-1 restores page 2, 125% zoom, and stage scroll after canvas sizing.
    const back = render(() => <ArtifactPdf bytes={rev1Bytes} title="Spec v1" visible view={rev1View} />)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 2 / 3'))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('125%')
    const canvasBack = screen.getByLabelText('Spec v1 page 2')
    await waitFor(() => expect(canvasBack.style.width).toBe('500px'))
    const stageBack = canvasBack.parentElement!
    await waitFor(() => expect(stageBack.scrollTop).toBe(220))
    expect(stageBack.scrollLeft).toBe(35)
    back.unmount()

    // Clamps an out-of-range persisted pageNumber to the document's page count.
    rev1View.pdf.pageNumber = 99
    const clamped = render(() => <ArtifactPdf bytes={rev1Bytes} title="Spec v1" visible view={rev1View} />)
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 3 / 3'))
    clamped.unmount()
  })

  it.each([2, 4])('honors page input while a replacement with %i pages loads', async (pages) => {
    const family = artifactFamilyViewState('pdf-worker', `loading-${pages}`)
    const [bytes, replace] = createSignal(new Uint8Array([1]))
    render(() => <ArtifactPdf bytes={bytes()} title="Report" visible view={family} />)
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(1))
    const next = screen.getByRole('button', { name: 'Next Page' })
    pdfMockState.numPages = pages
    replace(new Uint8Array([2]))
    expect(pdfMockState.loadingTasksCreated).toHaveLength(2)
    expect(pdfMockState.docsCreated).toHaveLength(1)
    fireEvent.click(next)
    fireEvent.click(next)
    expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 3 / 3')
    const target = Math.min(pages, 3)
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(2))
    expect(pdfMockState.docsCreated[1]!.getPage).toHaveBeenCalledWith(target)
    expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent(`Page ${target} / ${pages}`)
  })

  it('keeps the toolbar and canvas mounted and preserves viewport state across in-place revision byte switches', async () => {
    const familyView = artifactFamilyViewState('pdf-worker', 'pdf-family-1')
    const [bytes, setBytes] = createSignal(new TextEncoder().encode('%PDF-1.7\nrev-1\n%%EOF\n'))
    const [visible, setVisible] = createSignal(true)
    const view = render(() => <ArtifactPdf bytes={bytes()} title="Spec" visible={visible()} view={familyView} />)

    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 1 / 3'))
    fireEvent.click(screen.getByRole('button', { name: 'Next Page' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 2 / 3'))

    const canvas = screen.getByLabelText<HTMLCanvasElement>('Spec page 2')
    await waitFor(() => expect(canvas.style.width).toBe('500px'))
    const stage = canvas.parentElement!
    await waitFor(() => expect(pdfMockState.inFlightOnCanvas.get(canvas)).toBe(0))
    stage.scrollTop = 190
    stage.scrollLeft = 40
    fireEvent.scroll(stage)

    expect(familyView.pdf.scroll).toEqual({ top: 190, left: 40 })
    stage.scrollTop = 241
    stage.scrollLeft = 53
    // Switch bytes in place while holding renders: toolbar and canvas must stay mounted with no loading flash.
    pdfMockState.holdRenders = true
    const previousRenders = pdfMockState.deferredRenders.length
    pdfMockState.pageWidth = 480
    setBytes(new TextEncoder().encode('%PDF-1.7\nrev-2\n%%EOF\n'))
    expect(familyView.pdf.scroll).toEqual({ top: 241, left: 53 })
    expect(screen.queryByText('Loading PDF preview…')).toBeNull()
    expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 2 / 3')
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('125%')
    setVisible(false)

    await waitFor(() => expect(pdfMockState.docsCreated).toHaveLength(2))
    stage.scrollTop = 0
    stage.scrollLeft = 0
    fireEvent.scroll(stage)
    expect(pdfMockState.deferredRenders).toHaveLength(previousRenders)
    setVisible(true)
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(previousRenders + 1))
    const replacement = pdfMockState.deferredRenders[previousRenders]!
    expect(replacement).toMatchObject({ pageNum: 2, scale: 1.25, canvas })
    expect(canvas.style.width).toBe('600px')
    replacement.resolve()
    await waitFor(() => expect(pdfMockState.inFlightOnCanvas.get(canvas)).toBe(0))
    expect(stage.scrollTop).toBe(241)
    expect(stage.scrollLeft).toBe(53)

    // Switching to a shorter PDF revision clamps pageNumber to the new page count.
    pdfMockState.holdRenders = false
    pdfMockState.numPages = 1
    setBytes(new TextEncoder().encode('%PDF-1.7\nrev-3-short\n%%EOF\n'))
    await waitFor(() => expect(screen.getByTestId('pdf-page-indicator')).toHaveTextContent('Page 1 / 1'))
    expect(screen.getByRole('button', { name: 'Reset Zoom' })).toHaveTextContent('125%')

    // Switching to a corrupt revision clears the toolbar and renders the error status.
    pdfMockState.failWith = new Error('Corrupt PDF')
    setBytes(new TextEncoder().encode('%PDF-1.7\nrev-4-bad\n%%EOF\n'))
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('The PDF file could not be rendered.'))
    expect(screen.queryByRole('toolbar', { name: 'PDF controls' })).toBeNull()

    view.unmount()
  })

  it.each(['layout', 'press', 'vertical scroll'])('keeps the saved stage position when an unpainted smaller revision is superseded after a %s', async (action) => {
    const family = artifactFamilyViewState('pdf-worker', `superseded-small-pdf-${action}`)
    const [bytes, setBytes] = createSignal(new Uint8Array([1]))
    render(() => <ArtifactPdf bytes={bytes()} title="PDF" visible view={family} />)
    const canvas = await screen.findByLabelText<HTMLCanvasElement>('PDF page 1')
    await waitFor(() => expect(pdfMockState.inFlightOnCanvas.get(canvas)).toBe(0))
    const stage = canvas.parentElement!
    const scrollAxis = (initial: number, canvasSize: () => string) => {
      let offset = initial
      const clamp = (value: number) => Math.min(value, Math.max(0, Number.parseFloat(canvasSize()) - 250))
      return {
        get() {
          offset = clamp(offset)
          return offset
        },
        set(value: number) {
          offset = clamp(value)
        },
      }
    }
    Object.defineProperties(stage, {
      scrollTop: scrollAxis(190, () => canvas.style.height),
      scrollLeft: scrollAxis(40, () => canvas.style.width),
    })
    fireEvent.scroll(stage)

    pdfMockState.holdRenders = true
    pdfMockState.pageWidth = 100
    const scrollable = action === 'vertical scroll'
    pdfMockState.pageHeight = scrollable ? 350 : 100
    setBytes(new Uint8Array([2]))
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(2))
    const smaller = pdfMockState.deferredRenders[1]!
    expect(stage.scrollTop).toBe(scrollable ? 100 : 0)
    expect(stage.scrollLeft).toBe(0)
    if (action === 'press')
      fireEvent.pointerDown(stage)
    if (scrollable) {
      fireEvent.wheel(stage, { deltaY: -30 })
      stage.scrollTop = 70
    }
    fireEvent.scroll(stage)

    pdfMockState.pageWidth = 500
    pdfMockState.pageHeight = 800
    setBytes(new Uint8Array([3]))
    expect(smaller.cancelled).toBe(true)
    smaller.settleCancelled()
    await waitFor(() => expect(pdfMockState.deferredRenders).toHaveLength(3))
    const latest = pdfMockState.deferredRenders[2]!
    latest.resolve()
    await waitFor(() => expect(pdfMockState.inFlightOnCanvas.get(canvas)).toBe(0))
    const expectedTop = scrollable ? 70 : 190
    expect(stage.scrollTop).toBe(expectedTop)
    expect(stage.scrollLeft).toBe(40)
    expect(family.pdf.scroll).toEqual({ top: expectedTop, left: 40 })
  })

  it.each([
    {
      afterSizing: false,
      scrollEvent: true,
      top: 10,
      left: 55,
    },
    {
      afterSizing: false,
      scrollEvent: false,
      top: 0,
      left: 0,
    },
    {
      afterSizing: true,
      scrollEvent: false,
      top: 0,
      left: 0,
    },
  ])('keeps a reader scroll to $top/$left during replacement (after sizing $afterSizing, event $scrollEvent)', async ({ afterSizing, scrollEvent, top, left }) => {
    const family = artifactFamilyViewState('pdf-worker', `pdf-scroll-while-pending-${afterSizing}-${scrollEvent}`)
    const [bytes, setBytes] = createSignal(new Uint8Array([1]))
    render(() => <ArtifactPdf bytes={bytes()} title="Pending PDF" visible view={family} />)
    const canvas = await screen.findByLabelText<HTMLCanvasElement>('Pending PDF page 1')
    await waitFor(() => expect(pdfMockState.inFlightOnCanvas.get(canvas)).toBe(0))
    const stage = canvas.parentElement!
    stage.scrollTop = 190
    stage.scrollLeft = 42
    fireEvent.scroll(stage)
    expect(family.pdf.scroll).toEqual({ top: 190, left: 42 })

    const renderCount = pdfMockState.deferredRenders.length
    pdfMockState.holdRenders = true
    pdfMockState.pageWidth = 500
    setBytes(new Uint8Array([2]))
    expect(canvas.style.width).toBe('400px')
    const waitForCanvasSize = () => waitFor(() => expect(canvas.style.width).toBe('500px'))
    if (afterSizing)
      await waitForCanvasSize()
    fireEvent.wheel(stage, { deltaY: -180, deltaX: 13 })
    stage.scrollTop = top
    stage.scrollLeft = left
    if (scrollEvent)
      fireEvent.scroll(stage)

    await waitForCanvasSize()
    const replacement = pdfMockState.deferredRenders[renderCount]!
    expect(replacement.canvas).toBe(canvas)
    replacement.resolve()
    await waitFor(() => expect(pdfMockState.inFlightOnCanvas.get(canvas)).toBe(0))
    expect(stage.scrollTop).toBe(top)
    expect(stage.scrollLeft).toBe(left)
    expect(family.pdf.scroll).toEqual({ top, left })
  })
})
