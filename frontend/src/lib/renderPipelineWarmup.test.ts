import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mockPoolInitialize = vi.fn(() => Promise.resolve())

vi.mock('./markdownWorkerClient', () => ({
  renderMarkdownInWorker: vi.fn(() => Promise.resolve(null)),
}))
vi.mock('./highlightWorkerClient', () => ({
  tokenizeAsync: vi.fn(() => Promise.resolve(null)),
}))
vi.mock('./highlightsEngine', () => ({
  ensureHighlightsWasm: vi.fn(() => Promise.resolve(true)),
}))
vi.mock('./pierreWorkerPool', () => ({
  getPierreWorkerPool: vi.fn(() => ({ initialize: mockPoolInitialize })),
  resetPierreWorkerPoolForTests: vi.fn(),
}))
vi.mock('./renderArtifactStore', () => ({
  sweepArtifacts: vi.fn(() => Promise.resolve(0)),
}))

const { renderMarkdownInWorker } = await import('./markdownWorkerClient')
const { tokenizeAsync } = await import('./highlightWorkerClient')
const { ensureHighlightsWasm } = await import('./highlightsEngine')
const { getPierreWorkerPool } = await import('./pierreWorkerPool')
const { sweepArtifacts } = await import('./renderArtifactStore')
const {
  _resetWarmupForTest,
  isConstrainedStartupNetwork,
  scheduleRenderPipelineWarmup,
  WARMUP_CONSTRAINED_DELAY_MS,
  WARMUP_FALLBACK_DELAY_MS,
} = await import('./renderPipelineWarmup')

describe('renderPipelineWarmup', () => {
  beforeEach(() => {
    _resetWarmupForTest()
    vi.mocked(renderMarkdownInWorker).mockClear()
    vi.mocked(tokenizeAsync).mockClear()
    vi.mocked(ensureHighlightsWasm).mockReset().mockResolvedValue(true)
    vi.mocked(getPierreWorkerPool).mockClear()
    mockPoolInitialize.mockClear()
    vi.mocked(sweepArtifacts).mockClear()
    window.history.replaceState({}, '', '/')
    // The desktop viewport keeps these cases on the unconstrained path.
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }))
  })

  afterEach(() => {
    window.history.replaceState({}, '', '/')
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  it('warms markdown worker, highlight worker, highlights WASM, Pierre pool, and artifact sweep at idle', async () => {
    const callbacks: Array<() => void> = []
    vi.stubGlobal('requestIdleCallback', (cb: () => void) => {
      callbacks.push(cb)
      return 1
    })

    scheduleRenderPipelineWarmup()
    expect(callbacks).toHaveLength(1)
    expect(renderMarkdownInWorker).not.toHaveBeenCalled()

    callbacks[0]!()
    await vi.waitFor(() => {
      expect(mockPoolInitialize).toHaveBeenCalledTimes(1)
    })
    expect(vi.mocked(renderMarkdownInWorker).mock.calls[0]![0]).toContain('```ts')
    expect(tokenizeAsync).toHaveBeenCalledWith('typescript', 'const warm = 1')
    expect(ensureHighlightsWasm).toHaveBeenCalledTimes(1)
    expect(getPierreWorkerPool).toHaveBeenCalledTimes(1)
    expect(sweepArtifacts).toHaveBeenCalledTimes(1)
  })

  it('does not initialize the Pierre worker pool when highlights WASM is unavailable', async () => {
    vi.mocked(ensureHighlightsWasm).mockResolvedValue(false)
    const callbacks: Array<() => void> = []
    vi.stubGlobal('requestIdleCallback', (cb: () => void) => {
      callbacks.push(cb)
      return 1
    })

    scheduleRenderPipelineWarmup()
    callbacks[0]!()
    await vi.waitFor(() => {
      expect(ensureHighlightsWasm).toHaveBeenCalledTimes(1)
    })
    await Promise.resolve()
    expect(getPierreWorkerPool).not.toHaveBeenCalled()
    expect(mockPoolInitialize).not.toHaveBeenCalled()
  })

  it('skips scheduling warmup on /login', () => {
    window.history.replaceState({}, '', '/login')
    const ric = vi.fn()
    vi.stubGlobal('requestIdleCallback', ric)

    scheduleRenderPipelineWarmup()

    expect(ric).not.toHaveBeenCalled()
    expect(renderMarkdownInWorker).not.toHaveBeenCalled()
    expect(ensureHighlightsWasm).not.toHaveBeenCalled()
    expect(getPierreWorkerPool).not.toHaveBeenCalled()
  })

  it('schedules at most once per session', () => {
    const callbacks: Array<() => void> = []
    vi.stubGlobal('requestIdleCallback', (cb: () => void) => {
      callbacks.push(cb)
      return 1
    })
    scheduleRenderPipelineWarmup()
    scheduleRenderPipelineWarmup()
    expect(callbacks).toHaveLength(1)
  })

  it('schedules the warm-up where no Worker exists too', () => {
    vi.stubGlobal('Worker', undefined)
    const ric = vi.fn()
    vi.stubGlobal('requestIdleCallback', ric)
    scheduleRenderPipelineWarmup()
    expect(ric).toHaveBeenCalledOnce()
  })

  it('falls back to a timeout when requestIdleCallback is unavailable (Safari)', async () => {
    vi.stubGlobal('requestIdleCallback', undefined)
    vi.useFakeTimers()
    scheduleRenderPipelineWarmup()
    expect(renderMarkdownInWorker).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(WARMUP_FALLBACK_DELAY_MS)
    await vi.waitFor(() => {
      expect(mockPoolInitialize).toHaveBeenCalledTimes(1)
    })
    expect(renderMarkdownInWorker).toHaveBeenCalledTimes(1)
    expect(tokenizeAsync).toHaveBeenCalledTimes(1)
    expect(ensureHighlightsWasm).toHaveBeenCalledTimes(1)
    expect(sweepArtifacts).toHaveBeenCalledTimes(1)
  })

  it('defers far longer on a phone-width viewport instead of idle-forcing workers', async () => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: query.includes('max-width: 767px'),
      media: query,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }))
    expect(isConstrainedStartupNetwork()).toBe(true)

    const ric = vi.fn()
    vi.stubGlobal('requestIdleCallback', ric)
    vi.useFakeTimers()
    scheduleRenderPipelineWarmup()
    expect(ric).not.toHaveBeenCalled()
    expect(renderMarkdownInWorker).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(WARMUP_CONSTRAINED_DELAY_MS - 1)
    expect(renderMarkdownInWorker).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    await vi.waitFor(() => {
      expect(mockPoolInitialize).toHaveBeenCalledTimes(1)
    })
  })
})
