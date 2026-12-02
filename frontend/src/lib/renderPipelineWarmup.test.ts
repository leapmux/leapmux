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

  it('warms markdown worker, highlight worker, highlights WASM, and artifact sweep at idle without spawning the Pierre pool', async () => {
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
      expect(ensureHighlightsWasm).toHaveBeenCalledTimes(1)
    })
    await Promise.resolve()
    expect(vi.mocked(renderMarkdownInWorker).mock.calls[0]![0]).toContain('```ts')
    expect(tokenizeAsync).toHaveBeenCalledWith('typescript', 'const warm = 1')
    expect(getPierreWorkerPool).not.toHaveBeenCalled()
    expect(mockPoolInitialize).not.toHaveBeenCalled()
    expect(sweepArtifacts).toHaveBeenCalledTimes(1)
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
      expect(ensureHighlightsWasm).toHaveBeenCalledTimes(1)
    })
    expect(renderMarkdownInWorker).toHaveBeenCalledTimes(1)
    expect(tokenizeAsync).toHaveBeenCalledTimes(1)
    expect(getPierreWorkerPool).not.toHaveBeenCalled()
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
      expect(ensureHighlightsWasm).toHaveBeenCalledTimes(1)
    })
    expect(getPierreWorkerPool).not.toHaveBeenCalled()
  })

  it('swallows highlights WASM initialization rejections instead of leaking unhandled rejections', async () => {
    vi.mocked(ensureHighlightsWasm).mockRejectedValueOnce(new Error('wasm init failed'))
    const rejections: unknown[] = []
    const onUnhandled = (reason: unknown): void => {
      rejections.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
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
      await new Promise(resolve => setTimeout(resolve, 0))
      expect(rejections).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  it('skips warmup on auth ceremony paths and cancels idle execution after redirect to /login', () => {
    const callbacks: Array<() => void> = []
    vi.stubGlobal('requestIdleCallback', (cb: () => void) => {
      callbacks.push(cb)
      return 1
    })

    for (const ceremonyPath of [
      '/signup',
      '/setup',
      '/verify-email',
      '/elevate',
      '/recover-account',
      '/auth/callback',
    ]) {
      window.history.replaceState({}, '', ceremonyPath)
      scheduleRenderPipelineWarmup()
    }
    expect(callbacks).toHaveLength(0)

    // Scheduled on '/', then redirected to '/login' before idle fires: abort and allow rescheduling later.
    window.history.replaceState({}, '', '/')
    scheduleRenderPipelineWarmup()
    expect(callbacks).toHaveLength(1)

    window.history.replaceState({}, '', '/login')
    callbacks[0]!()
    expect(renderMarkdownInWorker).not.toHaveBeenCalled()
    expect(sweepArtifacts).not.toHaveBeenCalled()

    // Returning to '/' after sign-in can schedule again.
    window.history.replaceState({}, '', '/')
    scheduleRenderPipelineWarmup()
    expect(callbacks).toHaveLength(2)
  })
})
