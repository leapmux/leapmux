import type { ChartRuntime } from './chartRuntime'
import type { ChartResult } from '~/components/chat/model/chartResult'
import type { MergedTimeSeriesBucket, TokenBucketTotals } from '~/lib/usageAggregation'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { ChartResultBody } from '~/components/chat/results/chartResult'
import { UsageStackedChart } from '~/components/usage/UsageStackedChart'
import {
  _resetChartRuntimeForTest,
  loadChartRuntime,
  useChartRuntime,
} from './chartRuntime'

function createDeferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const FAKE_RUNTIME = {
  ChartSurface: (() => null) as unknown as ChartRuntime['ChartSurface'],
  buildChartResultDefinition: (() => ({})) as unknown as ChartRuntime['buildChartResultDefinition'],
  createWarmPrecisionTooltipOptions: (() => ({})) as unknown as ChartRuntime['createWarmPrecisionTooltipOptions'],
  buildStackedBarChartDefinition: (() => ({})) as unknown as ChartRuntime['buildStackedBarChartDefinition'],
  tagTopYTickLabel: (() => {}) as unknown as ChartRuntime['tagTopYTickLabel'],
} satisfies ChartRuntime

describe('chartRuntime', () => {
  let realBundle: ChartRuntime

  beforeAll(async () => {
    realBundle = await import('./chartRuntimeBundle')
  })

  afterEach(() => {
    vi.restoreAllMocks()
    _resetChartRuntimeForTest()
  })

  it('caches resolved runtime and returns it synchronously to subsequent consumers', async () => {
    let calls = 0
    _resetChartRuntimeForTest(async () => {
      calls += 1
      return FAKE_RUNTIME
    })

    const first = render(() => {
      const { runtime, failed } = useChartRuntime()
      return <div data-testid="first">{runtime() ? 'ready' : failed() ? 'failed' : 'loading'}</div>
    })

    await waitFor(() => {
      expect(first.getByTestId('first')).toHaveTextContent('ready')
    })
    expect(calls).toBe(1)

    const second = render(() => {
      const { runtime } = useChartRuntime()
      return <div data-testid="second">{runtime() ? 'sync-ready' : 'loading'}</div>
    })
    expect(second.getByTestId('second')).toHaveTextContent('sync-ready')
    expect(calls).toBe(1)
  })

  it('clears failed state and recovers all concurrently mounted consumers when one retries', async () => {
    let attempt = 0
    _resetChartRuntimeForTest(async () => {
      attempt += 1
      if (attempt === 1)
        throw new Error('chunk network error')
      return FAKE_RUNTIME
    })

    function Consumer(props: { id: string }) {
      const { runtime, failed, retry } = useChartRuntime()
      return (
        <div>
          <span data-testid={`status-${props.id}`}>
            {runtime() ? 'ready' : failed() ? 'failed' : 'loading'}
          </span>
          <button type="button" data-testid={`retry-${props.id}`} onClick={retry}>
            Retry
          </button>
        </div>
      )
    }

    const view = render(() => (
      <>
        <Consumer id="a" />
        <Consumer id="b" />
      </>
    ))

    await waitFor(() => {
      expect(view.getByTestId('status-a')).toHaveTextContent('failed')
      expect(view.getByTestId('status-b')).toHaveTextContent('failed')
    })

    fireEvent.click(view.getByTestId('retry-a'))

    await waitFor(() => {
      expect(view.getByTestId('status-a')).toHaveTextContent('ready')
      expect(view.getByTestId('status-b')).toHaveTextContent('ready')
    })
    expect(attempt).toBe(2)
  })

  it('ignores stale promise settlements after _resetChartRuntimeForTest', async () => {
    const staleResolve = createDeferred<ChartRuntime>()
    _resetChartRuntimeForTest(() => staleResolve.promise)
    const p1 = loadChartRuntime()

    const staleReject = createDeferred<ChartRuntime>()
    _resetChartRuntimeForTest(() => staleReject.promise)
    const p2 = loadChartRuntime().catch(() => undefined)

    // Reset to a fresh pending generation 3
    const fresh = createDeferred<ChartRuntime>()
    _resetChartRuntimeForTest(() => fresh.promise)

    const view = render(() => {
      const { runtime, failed } = useChartRuntime()
      return <div data-testid="state">{runtime() ? 'ready' : failed() ? 'failed' : 'loading'}</div>
    })

    // Settle stale generation 1 (resolve) and generation 2 (reject)
    staleResolve.resolve(FAKE_RUNTIME)
    staleReject.reject(new Error('stale failure'))
    await p1
    await p2

    // Generation 3 must still be loading, untouched by stale settlements
    expect(view.getByTestId('state')).toHaveTextContent('loading')

    // Resolving generation 3 transitions cleanly to ready
    fresh.resolve(FAKE_RUNTIME)
    await waitFor(() => {
      expect(view.getByTestId('state')).toHaveTextContent('ready')
    })
  })

  it('shows a Retry notice in UsageStackedChart on chunk-load failure and recovers on Retry', async () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    let attempt = 0
    _resetChartRuntimeForTest(async () => {
      attempt += 1
      if (attempt === 1)
        throw new Error('chunk failed')
      return realBundle
    })

    const totals: TokenBucketTotals = {
      uncachedInputTokens: 1000n,
      cacheReadTokens: 2000n,
      cacheWriteTokens: 0n,
      nonReasoningOutputTokens: 0n,
      reasoningTokens: 0n,
    }
    const timeSeries: MergedTimeSeriesBucket[] = [{
      key: '2026-12-01',
      localDayKey: '2026-12-01',
      label: '2026-12-01',
      epochMs: Date.UTC(2026, 11, 1),
      tokens: totals,
      turnCount: 1n,
      subagentTokens: 0n,
      overageTokens: 0n,
      zeroCacheTurns: 0n,
      cacheSavingsUsdMicros: 0n,
      costUsdMicros: null,
      totalTokens: 3000n,
      pricedTokens: 0n,
      unpricedTokens: 3000n,
      pricedRatio: 0,
      isPartialCost: false,
      isEstimatedCost: false,
    } as MergedTimeSeriesBucket]

    const view = render(() => (
      <UsageStackedChart timeSeries={timeSeries} totals={totals} metric="tokens" granularity="day" />
    ))

    const retryBtn = await view.findByRole('button', { name: 'Retry' })
    expect(view.getByRole('status')).toHaveTextContent('Could not load the chart renderer.')

    fireEvent.click(retryBtn)

    await waitFor(() => {
      expect(view.getByTestId('usage-chart-svg')).toBeInTheDocument()
    })
    expect(attempt).toBe(2)
  })

  it('falls back to ChartDataTables in ChartResultBody when the chart chunk fails to load and recovers on Retry', async () => {
    let attempt = 0
    _resetChartRuntimeForTest(async () => {
      attempt += 1
      if (attempt === 1)
        throw new Error('chunk failed')
      return realBundle
    })

    const source: ChartResult = {
      shape: 'bar',
      title: 'Sales',
      labels: ['Q1', 'Q2'],
      series: [{ label: 'Revenue', values: [10, 20] }],
    }

    const view = render(() => <ChartResultBody source={source} />)

    await waitFor(() => {
      expect(view.container.textContent).toContain('Could not load the chart renderer. Showing the chart data instead.')
      expect(view.container.querySelector('table')).not.toBeNull()
    })
    expect(view.container.textContent).toContain('Q1')
    expect(view.container.textContent).toContain('20')

    const retryBtn = view.getByRole('button', { name: 'Retry' })
    fireEvent.click(retryBtn)

    await waitFor(() => {
      expect(view.container.querySelector('svg[role="img"]')).not.toBeNull()
    })
    expect(attempt).toBe(2)
  })

  it('does not trigger runtime chunk loading when ChartResultBody renders in premeasureMode', () => {
    let loaderCalls = 0
    _resetChartRuntimeForTest(async () => {
      loaderCalls += 1
      return realBundle
    })

    const source: ChartResult = {
      shape: 'bar',
      labels: ['A', 'B'],
      series: [{ label: 'S', values: [3, 6] }],
    }

    const view = render(() => (
      <ChartResultBody source={source} premeasureMode={true} animationKey="w1:premeasure:c1" />
    ))
    expect(view.container.querySelector('svg')).toBeNull()
    expect(loaderCalls).toBe(0)
  })

  it('does not consume animationKey when ChartResultBody hides before a pending runtime load resolves', async () => {
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const deferred = createDeferred<ChartRuntime>()
    _resetChartRuntimeForTest(() => deferred.promise)

    const source: ChartResult = {
      shape: 'bar',
      labels: ['A', 'B'],
      series: [{ label: 'S', values: [3, 6] }],
    }
    const [visible, setVisible] = createSignal(true)

    const view = render(() => (
      <ChartResultBody source={source} animationKey="w1:pending:c1" visible={visible()} />
    ))

    // Scrolled away before chunk finishes loading
    setVisible(false)
    deferred.resolve(realBundle)
    await deferred.promise

    // Still hidden -> must not mount SVG or animate yet
    expect(view.container.querySelector('svg')).toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()

    // Becomes visible after resolution -> claims animationKey and animates once
    setVisible(true)
    await waitFor(() => {
      expect(view.container.querySelector('svg[role="img"]')).not.toBeNull()
    })
    expect(rafSpy).toHaveBeenCalled()
  })

  it('tracks RenderReadiness while the chart chunk is pending and clears it on load or failure', async () => {
    const source: ChartResult = {
      shape: 'bar',
      labels: ['A', 'B'],
      series: [{ label: 'S', values: [3, 6] }],
    }

    // Load success path: pending while chunk promise is unresolved, measurable once loaded.
    const deferredLoad = createDeferred<ChartRuntime>()
    _resetChartRuntimeForTest(() => deferredLoad.promise)

    let loadScope!: ReturnType<typeof createRenderReadinessScope>
    const loadView = render(() => {
      loadScope = createRenderReadinessScope()
      return <ChartResultBody source={source} readiness={loadScope} />
    })
    expect(loadScope.pending()).toBe(true)
    expect(loadScope.measurable()).toBe(false)

    deferredLoad.resolve(realBundle)
    await waitFor(() => {
      expect(loadScope.pending()).toBe(false)
      expect(loadScope.measurable()).toBe(true)
    })
    loadView.unmount()

    // Load failure path: pending clears when the chart falls back to data tables.
    const deferredFail = createDeferred<ChartRuntime>()
    _resetChartRuntimeForTest(() => deferredFail.promise)

    let failScope!: ReturnType<typeof createRenderReadinessScope>
    const failView = render(() => {
      failScope = createRenderReadinessScope()
      return <ChartResultBody source={source} readiness={failScope} />
    })
    expect(failScope.pending()).toBe(true)

    deferredFail.reject(new Error('network error'))
    await waitFor(() => {
      expect(failScope.pending()).toBe(false)
      expect(failScope.measurable()).toBe(true)
    })
    expect(failView.container.querySelector('table')).not.toBeNull()
  })
})
