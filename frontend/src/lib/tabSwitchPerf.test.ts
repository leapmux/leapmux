import { afterEach, describe, expect, it, vi } from 'vitest'
import { beginTabSwitchTrace, finishTabSwitchPaint, markTabSwitchStage, runTabSwitchTrace } from './tabSwitchPerf'

describe('tabSwitchPerf', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('acts as a no-op with zero marks or samples when disabled', () => {
    const fakeWindow: Record<string, unknown> = { __LEAPMUX_PERF_TRACE__: false }
    const markSpy = vi.spyOn(performance, 'mark')
    const measureSpy = vi.spyOn(performance, 'measure')
    vi.stubGlobal('window', fakeWindow)

    const sample = beginTabSwitchTrace('tab', 'agent-1')
    markTabSwitchStage(sample, 'scrollCaptureEnd')
    markTabSwitchStage(sample, 'batchEnd')
    finishTabSwitchPaint(sample)
    markTabSwitchStage(sample, 'focusReady')

    expect(sample).toBeNull()
    expect(fakeWindow.__leapmuxSwitchTraces).toBeUndefined()
    expect(markSpy).not.toHaveBeenCalled()
    expect(measureSpy).not.toHaveBeenCalled()
  })

  it('does not throw when window is undefined', () => {
    vi.stubGlobal('window', undefined)

    const sample = beginTabSwitchTrace('workspace', 'ws-1')
    expect(sample).toBeNull()
    expect(() => {
      markTabSwitchStage(sample, 'batchEnd')
      finishTabSwitchPaint(sample)
    }).not.toThrow()
  })

  it('records ordered monotonic stages and Performance API entries when enabled', () => {
    const fakeWindow: {
      __LEAPMUX_PERF_TRACE__?: boolean
      __leapmuxSwitchTraces?: unknown[]
    } = { __LEAPMUX_PERF_TRACE__: true }
    vi.stubGlobal('window', fakeWindow)

    const frames: FrameRequestCallback[] = []
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      frames.push(cb)
      return frames.length
    })

    let now = 100
    vi.spyOn(performance, 'now').mockImplementation(() => {
      now += 2.5
      return now
    })
    const markSpy = vi.spyOn(performance, 'mark')
    const measureSpy = vi.spyOn(performance, 'measure')

    const sample = beginTabSwitchTrace('tab', 'agent-42')
    expect(sample).not.toBeNull()
    markTabSwitchStage(sample, 'scrollCaptureEnd')
    markTabSwitchStage(sample, 'batchEnd')
    finishTabSwitchPaint(sample)
    expect(sample?.firstPaint).toBeUndefined()
    expect(frames).toHaveLength(1)

    frames[0]!(now)
    markTabSwitchStage(sample, 'focusReady')

    expect(fakeWindow.__leapmuxSwitchTraces).toEqual([sample])
    expect(sample?.kind).toBe('tab')
    expect(sample?.target).toBe('agent-42')
    expect(sample?.start).toBe(102.5)
    expect(sample?.scrollCaptureEnd).toBe(2.5)
    expect(sample?.batchEnd).toBe(5)
    expect(sample?.firstPaint).toBe(7.5)
    expect(sample?.focusReady).toBe(10)
    expect(markSpy).toHaveBeenCalledWith(`leapmux:switch:${sample!.id}:start`)
    expect(markSpy).toHaveBeenCalledWith(`leapmux:switch:${sample!.id}:firstPaint`)
    expect(measureSpy).toHaveBeenCalledWith(
      `leapmux:switch:${sample!.id}:to:firstPaint`,
      `leapmux:switch:${sample!.id}:start`,
      `leapmux:switch:${sample!.id}:firstPaint`,
    )
  })

  it('records firstPaint immediately when requestAnimationFrame is absent', () => {
    const fakeWindow: {
      __LEAPMUX_PERF_TRACE__?: boolean
      __leapmuxSwitchTraces?: unknown[]
    } = { __LEAPMUX_PERF_TRACE__: true }
    vi.stubGlobal('window', fakeWindow)
    vi.stubGlobal('requestAnimationFrame', undefined)

    const sample = beginTabSwitchTrace('reveal', 'term-1')
    finishTabSwitchPaint(sample)

    expect(sample?.firstPaint).toBeGreaterThanOrEqual(0)
  })

  it('suppresses nested beginTabSwitchTrace calls inside runTabSwitchTrace', () => {
    const fakeWindow: {
      __LEAPMUX_PERF_TRACE__?: boolean
      __leapmuxSwitchTraces?: unknown[]
    } = { __LEAPMUX_PERF_TRACE__: true }
    vi.stubGlobal('window', fakeWindow)
    vi.stubGlobal('requestAnimationFrame', undefined)

    let innerTrace: unknown = 'unset'
    runTabSwitchTrace('reveal', 'agent-1', () => {
      innerTrace = beginTabSwitchTrace('tab', 'agent-1')
    })

    expect(innerTrace).toBeNull()
    expect(fakeWindow.__leapmuxSwitchTraces).toHaveLength(1)
    expect((fakeWindow.__leapmuxSwitchTraces![0] as { kind: string, batchEnd?: number }).kind).toBe('reveal')
    expect((fakeWindow.__leapmuxSwitchTraces![0] as { batchEnd?: number }).batchEnd).toBeGreaterThanOrEqual(0)
  })
})
