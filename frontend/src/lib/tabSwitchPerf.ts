import { batch } from 'solid-js'
import { requestFrame } from '~/lib/animationFrame'
import { monotonicNow } from '~/lib/monotonicNow'

export type TabSwitchTraceKind = 'tab' | 'workspace' | 'reveal'

export type TabSwitchStage = 'scrollCaptureEnd' | 'batchEnd' | 'focusReady'

export interface TabSwitchTraceSample {
  id: number
  kind: TabSwitchTraceKind
  target: string
  start: number
  scrollCaptureEnd?: number
  batchEnd?: number
  firstPaint?: number
  focusReady?: number
}

declare global {
  interface Window {
    __LEAPMUX_PERF_TRACE__?: boolean
    __leapmuxSwitchTraces?: TabSwitchTraceSample[]
  }
}

const MAX_TRACE_SAMPLES = 200
let nextTraceId = 0
let activeTraceDepth = 0

function safeMark(name: string): void {
  if (typeof performance !== 'undefined' && typeof performance.mark === 'function')
    performance.mark(name)
}

function safeMeasure(name: string, startMark: string, endMark: string): void {
  if (typeof performance !== 'undefined' && typeof performance.measure === 'function') {
    try {
      performance.measure(name, startMark, endMark)
    }
    catch {
      // External callers can clear performance marks between start and end.
    }
  }
}

function startMarkName(id: number): string {
  return `leapmux:switch:${id}:start`
}

function stageMarkName(id: number, stage: TabSwitchStage | 'firstPaint'): string {
  return `leapmux:switch:${id}:${stage}`
}

function stageMeasureName(id: number, stage: TabSwitchStage | 'firstPaint'): string {
  return `leapmux:switch:${id}:to:${stage}`
}

function recordStage(sample: TabSwitchTraceSample, stage: TabSwitchStage | 'firstPaint'): void {
  sample[stage] = Math.max(0, monotonicNow() - sample.start)
  const endMark = stageMarkName(sample.id, stage)
  safeMark(endMark)
  safeMeasure(stageMeasureName(sample.id, stage), startMarkName(sample.id), endMark)
}

/**
 * Starts a tab- or workspace-switch trace when `window.__LEAPMUX_PERF_TRACE__`
 * is `true` and no outer composite trace (`runTabSwitchTrace`) is active.
 * Returns `null` with zero allocations when disabled, nested, or when `window`
 * is absent.
 */
export function beginTabSwitchTrace(
  kind: TabSwitchTraceKind,
  target: string,
): TabSwitchTraceSample | null {
  if (activeTraceDepth > 0 || typeof window === 'undefined' || window.__LEAPMUX_PERF_TRACE__ !== true)
    return null
  const id = ++nextTraceId
  const start = monotonicNow()
  const sample: TabSwitchTraceSample = {
    id,
    kind,
    target,
    start,
  }
  const traces = (window.__leapmuxSwitchTraces ??= [])
  traces.push(sample)
  if (traces.length > MAX_TRACE_SAMPLES)
    traces.splice(0, traces.length - MAX_TRACE_SAMPLES)
  safeMark(startMarkName(id))
  return sample
}

/**
 * Records a monotonic elapsed duration (in ms from `sample.start`) and a
 * Performance API mark and measure for one switch stage. No-op when `sample`
 * is `null`.
 */
export function markTabSwitchStage(
  sample: TabSwitchTraceSample | null,
  stage: TabSwitchStage,
): void {
  if (sample === null)
    return
  recordStage(sample, stage)
}

/**
 * Schedules recording `firstPaint` on the next animation frame (or immediately
 * when `requestAnimationFrame` is unavailable). No-op when `sample` is `null`.
 */
export function finishTabSwitchPaint(sample: TabSwitchTraceSample | null): void {
  if (sample === null)
    return
  requestFrame(() => {
    recordStage(sample, 'firstPaint')
  })
}

/**
 * Runs a composite switch inside a single Solid `batch(...)` under one outer
 * trace, suppressing nested inner traces and recording `batchEnd` strictly
 * after the outer batch flushes.
 */
export function runTabSwitchTrace<T>(
  kind: TabSwitchTraceKind,
  target: string,
  fn: (trace: TabSwitchTraceSample | null) => T,
): T {
  const trace = beginTabSwitchTrace(kind, target)
  activeTraceDepth++
  let result!: T
  try {
    result = batch(() => fn(trace))
  }
  finally {
    activeTraceDepth--
  }
  markTabSwitchStage(trace, 'batchEnd')
  finishTabSwitchPaint(trace)
  return result
}
