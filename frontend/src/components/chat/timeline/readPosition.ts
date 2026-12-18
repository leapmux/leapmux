import type { Accessor } from 'solid-js'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'

export const READ_AWAY_MS = 600_000
export const READ_REPORT_INTERVAL_MS = 5_000

export interface ReturnPoint {
  seq: bigint
  atMs: number
}

export interface StoredReadPosition {
  seq: bigint
  readAtMs: number | undefined
}

export type ReturnPointDecision
  = | { kind: 'keep' }
    | { kind: 'clear' }
    | { kind: 'set', point: ReturnPoint }

export interface ReadPositionDeps {
  /** Read the stored position. Rejects when the Worker is unavailable. */
  get: () => Promise<StoredReadPosition>
  /** Report a position. Rejects when the Worker refuses or is unavailable. It must read no reactive value (see `now`). */
  advance: (seq: bigint) => Promise<void>
  /** The highest sequence that the reader has seen in this view. Absent with no loaded row. */
  seenSeq: () => bigint | undefined
  /** The highest sequence of the timeline. */
  maxSeq: () => bigint
  /** False in an archived workspace. */
  enabled: Accessor<boolean>
  /** True while the pane is shown and the timeline is loaded. */
  shown: Accessor<boolean>
  /** Optional reactive synced read position pushed by Worker AgentStateLevel. */
  synced?: Accessor<StoredReadPosition | undefined>
  /** The clock. The cleanup of the view calls `now` and `advance`, so neither one can read a prop or a memo. */
  now?: () => number
}

export interface ReadPosition {
  returnPoint: Accessor<ReturnPoint | undefined>
  /** An input of the reader in this chat. */
  noteInput: () => void
  dismiss: () => void
}

/** The pure rule of a visit. */
export function decideReturnPoint(
  stored: StoredReadPosition,
  nowMs: number,
  maxSeq: bigint,
): ReturnPointDecision {
  if (stored.readAtMs === undefined || nowMs - stored.readAtMs < READ_AWAY_MS)
    return { kind: 'keep' }
  if (stored.seq >= 1n && stored.seq < maxSeq) {
    return {
      kind: 'set',
      point: { seq: stored.seq, atMs: stored.readAtMs },
    }
  }
  return { kind: 'clear' }
}

function maxSeq(a: bigint | undefined, b: bigint): bigint {
  return a !== undefined && a > b
    ? a
    : b
}

/**
 * Per-view read position controller: runs visits to detect new rows after an absence,
 * throttles advance reports, and serializes get/advance requests one at a time.
 */
export function createReadPosition(deps: ReadPositionDeps): ReadPosition {
  const now = deps.now ?? Date.now
  const [returnPoint, setReturnPoint] = createSignal<ReturnPoint | undefined>(undefined)
  const [documentVisible, setDocumentVisible] = createSignal(document.visibilityState === 'visible')

  let inFlight: 'none' | 'get' | 'advance' = 'none'
  let visitGeneration = 0
  let lastActivityMs: number | undefined
  let lastReportSentMs: number | undefined
  let pendingVisit = false
  let pendingAdvanceSeq: bigint | undefined
  let trailingSeq: bigint | undefined
  let trailingTimer: ReturnType<typeof setTimeout> | undefined
  let deferredAbsence: ReturnPoint | undefined
  let highestSyncedSeq = 0n
  let prevActive = false
  let disposed = false

  function isViewActive(): boolean {
    return untrack(deps.shown) && untrack(documentVisible)
  }

  function clearTrailingTimer(): void {
    if (trailingTimer !== undefined) {
      clearTimeout(trailingTimer)
      trailingTimer = undefined
    }
  }

  function pump(): void {
    if (disposed || inFlight !== 'none' || !untrack(deps.enabled))
      return

    if (pendingVisit) {
      pendingVisit = false
      if (isViewActive()) {
        inFlight = 'get'
        const gen = ++visitGeneration
        const visitNow = now()
        const visitMaxSeq = untrack(deps.maxSeq)
        void deps.get().then(
          (stored) => {
            if (disposed || gen !== visitGeneration || !untrack(deps.enabled))
              return
            lastActivityMs = visitNow
            const currentMaxSeq = untrack(deps.maxSeq)
            const effectiveMaxSeq = currentMaxSeq > visitMaxSeq
              ? currentMaxSeq
              : visitMaxSeq
            const decision = decideReturnPoint(stored, visitNow, effectiveMaxSeq)
            if (decision.kind === 'set') {
              deferredAbsence = undefined
              setReturnPoint(decision.point)
            }
            else if (decision.kind === 'clear') {
              setReturnPoint(undefined)
              // When the visit runs before reconnect catch-up raises maxSeq, arm a deferred
              // return point so incoming catch-up rows above stored.seq still show "New since".
              deferredAbsence = stored.readAtMs !== undefined
                && visitNow - stored.readAtMs >= READ_AWAY_MS
                && stored.seq >= 1n
                && stored.seq >= effectiveMaxSeq
                ? { seq: stored.seq, atMs: stored.readAtMs }
                : undefined
            }
            else {
              deferredAbsence = undefined
            }
          },
          () => {
            // A failed read changes nothing.
          },
        ).finally(() => {
          if (inFlight === 'get')
            inFlight = 'none'
          pump()
        })
        return
      }
    }

    if (pendingAdvanceSeq !== undefined) {
      const seq = pendingAdvanceSeq
      pendingAdvanceSeq = undefined
      if (seq > highestSyncedSeq)
        highestSyncedSeq = seq
      inFlight = 'advance'
      lastReportSentMs = now()
      void deps.advance(seq).then(
        () => {},
        () => {
          // A failed report is not retried before the next input.
        },
      ).finally(() => {
        if (inFlight === 'advance')
          inFlight = 'none'
        pump()
      })
    }
  }

  function requestVisit(): void {
    if (disposed || !untrack(deps.enabled) || !isViewActive())
      return
    deferredAbsence = undefined
    visitGeneration++
    pendingVisit = true
    pump()
  }

  function flushTrailingIntoQueue(): void {
    clearTrailingTimer()
    if (trailingSeq !== undefined) {
      pendingAdvanceSeq = maxSeq(pendingAdvanceSeq, trailingSeq)
      trailingSeq = undefined
    }
    pump()
  }

  /**
   * Send the pending position now. It runs on `pagehide` and in the cleanup, so it reads no accessor
   * of `deps`: a read of a stale one during a disposal runs the owner of this view again, inside the
   * disposal of that same owner. It needs no check of `enabled` either, because the effect below drops
   * the pending position when `enabled` turns false.
   */
  function flushImmediately(): void {
    clearTrailingTimer()
    const seq = trailingSeq !== undefined
      ? maxSeq(pendingAdvanceSeq, trailingSeq)
      : pendingAdvanceSeq
    trailingSeq = undefined
    pendingAdvanceSeq = undefined
    if (seq === undefined)
      return
    if (seq > highestSyncedSeq)
      highestSyncedSeq = seq
    // A report sent on pagehide or cleanup passes any in-flight read, so ignore that read's response.
    visitGeneration++
    lastReportSentMs = now()
    void deps.advance(seq).catch(() => {})
  }

  function scheduleReport(t: number): void {
    const seq = untrack(deps.seenSeq)
    if (seq === undefined) {
      pump()
      return
    }
    if (
      trailingTimer === undefined
      && (lastReportSentMs === undefined || t - lastReportSentMs >= READ_REPORT_INTERVAL_MS)
    ) {
      pendingAdvanceSeq = maxSeq(pendingAdvanceSeq, seq)
      pump()
      return
    }
    trailingSeq = maxSeq(trailingSeq, seq)
    if (trailingTimer === undefined) {
      const elapsed = lastReportSentMs === undefined
        ? 0
        : t - lastReportSentMs
      const delay = Math.max(0, READ_REPORT_INTERVAL_MS - elapsed)
      trailingTimer = setTimeout(() => {
        trailingTimer = undefined
        if (disposed || !untrack(deps.enabled))
          return
        if (trailingSeq !== undefined) {
          pendingAdvanceSeq = maxSeq(pendingAdvanceSeq, trailingSeq)
          trailingSeq = undefined
          pump()
        }
      }, delay)
    }
    pump()
  }

  function noteInput(): void {
    if (disposed || !untrack(deps.enabled))
      return
    deferredAbsence = undefined
    const t = now()
    if (lastActivityMs !== undefined && t - lastActivityMs >= READ_AWAY_MS && isViewActive()) {
      visitGeneration++
      pendingVisit = true
    }
    lastActivityMs = t
    scheduleReport(t)
  }

  function dismiss(): void {
    if (disposed)
      return
    deferredAbsence = undefined
    setReturnPoint(undefined)
    visitGeneration++
    pendingVisit = false
    if (!untrack(deps.enabled))
      return
    const t = now()
    lastActivityMs = t
    scheduleReport(t)
  }

  createEffect(() => {
    const enabled = deps.enabled()
    const active = deps.shown() && documentVisible()
    if (!enabled) {
      prevActive = false
      deferredAbsence = undefined
      visitGeneration++
      pendingVisit = false
      pendingAdvanceSeq = undefined
      trailingSeq = undefined
      clearTrailingTimer()
      setReturnPoint(undefined)
      return
    }
    if (active && !prevActive) {
      prevActive = true
      requestVisit()
    }
    else if (!active && prevActive) {
      prevActive = false
      flushTrailingIntoQueue()
    }
  })

  createEffect(() => {
    const enabled = deps.enabled()
    const max = deps.maxSeq()
    if (!enabled || deferredAbsence === undefined)
      return
    if (max > deferredAbsence.seq) {
      const point = deferredAbsence
      deferredAbsence = undefined
      setReturnPoint(point)
    }
  })

  createEffect(() => {
    const enabled = deps.enabled()
    const remote = deps.synced?.()
    if (!enabled || remote === undefined || remote.seq <= highestSyncedSeq)
      return
    highestSyncedSeq = remote.seq
    const currentMax = untrack(deps.maxSeq)
    const currentReturnPoint = untrack(returnPoint)
    if (currentReturnPoint !== undefined) {
      if (remote.seq >= currentMax) {
        deferredAbsence = undefined
        setReturnPoint(undefined)
      }
      else if (remote.seq > currentReturnPoint.seq) {
        setReturnPoint({
          seq: remote.seq,
          atMs: remote.readAtMs ?? currentReturnPoint.atMs,
        })
      }
      return
    }
    if (deferredAbsence !== undefined && remote.seq > deferredAbsence.seq) {
      deferredAbsence = {
        seq: remote.seq,
        atMs: remote.readAtMs ?? deferredAbsence.atMs,
      }
    }
  })

  const onVisibilityChange = () => {
    const visible = document.visibilityState === 'visible'
    const wasVisible = untrack(documentVisible)
    setDocumentVisible(visible)
    if (visible && wasVisible)
      requestVisit()
  }
  const onPageHide = () => {
    flushImmediately()
  }

  document.addEventListener('visibilitychange', onVisibilityChange)
  window.addEventListener('pagehide', onPageHide)

  onCleanup(() => {
    document.removeEventListener('visibilitychange', onVisibilityChange)
    window.removeEventListener('pagehide', onPageHide)
    flushImmediately()
    disposed = true
  })

  return {
    returnPoint,
    noteInput,
    dismiss,
  }
}
