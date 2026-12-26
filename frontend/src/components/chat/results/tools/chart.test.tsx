import type { ResolvedCall, ToolRowView } from './renderer'
import type { ArtifactInlineContext } from '~/components/artifacts/artifactInlineContext'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { preloadChartRuntimeForTest } from '~/components/charts/chartRuntime'
import { checkKindModule } from '~/test-support/kindTestHarness'
import { chartRenderer } from './chart'

// jsdom does not provide ResizeObserver, which the shared layouts observe with.
beforeAll(async () => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
  await preloadChartRuntimeForTest()
})

const SAMPLE_CALL: ResolvedCall<'chart'> = {
  kind: 'chart',
  id: 'call-chart-1',
  name: 'chart',
  request: { spec: '{}', title: 'Latency' },
  result: {
    shape: 'bar',
    title: 'Latency',
    labels: ['P50', 'P99'],
    series: [{ label: 'ms', values: [12, 48] }],
  },
  status: 'completed',
  images: [],
}

function makeView(context?: ToolRowView['context']): ToolRowView {
  return {
    role: 'result',
    hasRequestRow: false,
    expanded: () => true,
    setExpanded: () => {},
    imageIndexOffset: 0,
    onSummaryOverflow: () => {},
    context,
  }
}

describe('chart renderer', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  checkKindModule({
    kind: 'chart',
    request: { spec: '{}', title: 'Latency' },
    titlePart: 'Latency',
    result: { shape: 'bar', labels: [], series: [] },
  })

  it('forwards premeasureMode, artifact visibility, and session animationKey to ChartResultBody', () => {
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const [visible, setVisible] = createSignal(false)
    const artifact: ArtifactInlineContext = {
      workerId: 'w-1',
      workspaceId: 'ws-1',
      messageId: 'msg-1',
      messageSeq: 1n,
      lookup: () => undefined,
      failed: () => false,
      retry: () => {},
      visible,
      open: () => {},
      openAsChild: () => {},
    }

    // premeasureMode suppresses SVG mount and animation
    const premeasured = render(() => chartRenderer.result(SAMPLE_CALL, makeView({ premeasureMode: true, artifact })))
    expect(premeasured.container.querySelector('svg')).toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()
    premeasured.unmount()

    // Live mount with artifact.visible() === false stays unmounted until visible flips true
    const live = render(() => chartRenderer.result(SAMPLE_CALL, makeView({ premeasureMode: false, artifact })))
    expect(live.container.querySelector('svg')).toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()

    setVisible(true)
    expect(live.container.querySelector('svg[role="img"]')).not.toBeNull()
    expect(rafSpy).toHaveBeenCalled()
    live.unmount()

    // Remounting the same workerId:messageId:call.id skips entrance animation
    rafSpy.mockClear()
    const remounted = render(() => chartRenderer.result(SAMPLE_CALL, makeView({ premeasureMode: false, artifact })))
    expect(remounted.container.querySelector('svg[role="img"]')).not.toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()
    remounted.unmount()

    // Without artifact context, renders immediately with undefined animationKey (animates cleanly)
    rafSpy.mockClear()
    const standalone = render(() => chartRenderer.result(SAMPLE_CALL, makeView()))
    expect(standalone.container.querySelector('svg[role="img"]')).not.toBeNull()
    expect(rafSpy).toHaveBeenCalled()
  })
})
