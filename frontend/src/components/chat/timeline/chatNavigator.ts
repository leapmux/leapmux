import type { Accessor } from 'solid-js'
import type { SeekLanding, SeekOutcome } from '../chatSeek'
import type { TimelineEntry } from './landmark'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { createEffect, createMemo, createSignal, untrack } from 'solid-js'
import { lowerBoundBySeq } from '~/lib/binarySearch'
import { LANDMARK_LANES } from './landmark'

export type StepTarget = 'prompt' | 'attention' | 'error'

export interface JumpOptions {
  /** The place that Back returns to. Default: the scroll state at the call. */
  origin?: SavedViewportScroll
  /** The distance of the row top below the top of the view. Default: ROW_ALIGN_OFFSET_PX. */
  alignOffsetPx?: number
  /** How to pick the loaded row when the exact seq is absent. Default: 'nearest'. */
  landing?: SeekLanding
}

export interface ChatExternalOrigin {
  get: () => SavedViewportScroll | undefined
  set: (origin: SavedViewportScroll | undefined) => void
}

export interface ChatHistoryBridge {
  /** Optional external origin backing (from global history store) so the origin survives pane eviction. */
  externalOrigin?: ChatExternalOrigin | undefined
  /** Called after a deliberate chat jump commits so global history can record the landmark. */
  onJumpCommitted?: ((before: SavedViewportScroll | undefined, after: SavedViewportScroll | undefined, cause: 'visit' | 'cycle') => void) | undefined
  /** Delegate `back()` to global history when the origin visit is still live in the global stack. */
  jumpToExternalOrigin?: (() => boolean) | undefined
}

export interface ChatNavigatorDeps {
  entries: Accessor<readonly TimelineEntry[]>
  /** The fractional sequence at the aligned top of the view, or null with no loaded row. */
  seqAtViewportTop: Accessor<number | null>
  /** Reactive tail-follow state so bottom-clamped landings react when follow mode toggles. */
  atBottom?: Accessor<boolean>
  /** Reactive content scroll offset (px) so landings react inside bottom-clamped regions. */
  scrollTop?: Accessor<number>
  scrollState: () => SavedViewportScroll | undefined
  jumpToSeq: (seq: bigint, alignOffsetPx?: number, landing?: SeekLanding) => Promise<SeekOutcome>
  jumpToAnchor: (anchor: { seq: bigint, offsetWithinRow: number }) => Promise<SeekOutcome>
  scrollToBottom: () => void
  /** Optional global history bridge for origin persistence and landmark jump reporting. */
  globalHistory?: ChatHistoryBridge | undefined
}

export interface ChatNavigator {
  /** Land on `seq`. Records the origin when none is recorded. */
  jumpTo: (seq: bigint, options?: JumpOptions) => Promise<boolean>
  /** Jump to the live bottom of the transcript. Records the origin when none is recorded. */
  jumpToBottom: () => void
  /** Record the navigation to a message placed by the exact loaded-row seek. */
  jumpToLoadedMessage: (seq: bigint, place: () => Promise<SeekOutcome>, options?: { recordHistory?: boolean, cause?: 'visit' | 'cycle' }) => Promise<SeekOutcome>
  /** Put the view back at `origin`. Records nothing. */
  restoreOrigin: (origin: SavedViewportScroll) => void
  /** Return to the recorded origin and forget it. */
  back: () => void
  /** Forget any recorded Back origin without scrolling (e.g. on send or jump-to-bottom). */
  clearOrigin: () => void
  canGoBack: Accessor<boolean>
  /** Land on the nearest entry of `target` in `direction`. */
  step: (target: StepTarget, direction: -1 | 1) => void
  /** Whether a step of `target` in `direction` has a landmark to land on. */
  canStep: (target: StepTarget, direction: -1 | 1) => boolean
  /** The sequence of the row at the aligned top of the view. Absent with no loaded row. */
  currentSeq: Accessor<bigint | undefined>
}

function isRecordableOrigin(state: SavedViewportScroll | undefined): state is SavedViewportScroll {
  if (!state)
    return false
  return state.atBottom || state.anchor?.seq !== undefined
}

function sameScrollSpot(a: SavedViewportScroll | undefined, b: SavedViewportScroll | undefined): boolean {
  if (!a || !b)
    return false
  if (a.atBottom !== b.atBottom)
    return false
  if (a.anchor?.id !== b.anchor?.id || a.anchor?.seq !== b.anchor?.seq)
    return false
  const offsetA = a.anchor?.offsetWithinRow ?? 0
  const offsetB = b.anchor?.offsetWithinRow ?? 0
  return Math.abs(offsetA - offsetB) <= 1
}

function returnedToOrigin(saved: SavedViewportScroll, current: SavedViewportScroll | undefined): boolean {
  if (!current)
    return false
  if (saved.atBottom && current.atBottom)
    return true
  return sameScrollSpot(saved, current)
}

function matchesTarget(entry: TimelineEntry, target: StepTarget): boolean {
  switch (target) {
    case 'prompt':
      return entry.role === 'prompt'
    case 'attention':
      return LANDMARK_LANES[entry.role] === 'attention'
    case 'error':
      return entry.countsAsError
  }
}

interface LandingRecord {
  seq: bigint
  state: SavedViewportScroll
  viewportTop: number | null
  scrollTop: number | undefined
}

interface PromptEndpoints {
  first: bigint | undefined
  last: bigint | undefined
}

/**
 * The one place that moves the chat view for a landmark: tracks Back origin,
 * handles stepping between prompts / attention landmarks / errors, and derives currentSeq.
 */
export function createChatNavigator(deps: ChatNavigatorDeps): ChatNavigator {
  const [localOrigin, setLocalOrigin] = createSignal<SavedViewportScroll | undefined>(undefined)
  const origin = () => deps.globalHistory?.externalOrigin
    ? deps.globalHistory.externalOrigin.get()
    : localOrigin()
  const setOrigin = (next: SavedViewportScroll | undefined) => {
    if (deps.globalHistory?.externalOrigin)
      deps.globalHistory.externalOrigin.set(next)
    else
      setLocalOrigin(next)
  }
  const [lastLanding, setLastLanding] = createSignal<LandingRecord | undefined>(undefined)

  let jumpEpoch = 0

  const currentSeq = createMemo<bigint | undefined>(() => {
    const seq = deps.seqAtViewportTop()
    if (seq === null || !Number.isFinite(seq))
      return undefined
    return BigInt(Math.floor(seq))
  })

  // Track only the first and last prompt sequence numbers with value equality so
  // non-prompt landmarks and agentWorking toggles never invalidate prompt step buttons.
  const promptEndpoints = createMemo<PromptEndpoints>(() => {
    const entries = deps.entries()
    let first: bigint | undefined
    let last: bigint | undefined
    for (let i = 0; i < entries.length; i++) {
      const entry = entries[i]
      if (entry && matchesTarget(entry, 'prompt')) {
        first = entry.seq
        break
      }
    }
    if (first !== undefined) {
      for (let i = entries.length - 1; i >= 0; i--) {
        const entry = entries[i]
        if (entry && matchesTarget(entry, 'prompt')) {
          last = entry.seq
          break
        }
      }
    }
    return { first, last }
  }, { first: undefined, last: undefined }, {
    equals: (a, b) => a.first === b.first && a.last === b.last,
  })

  function landingStillValid(landing: LandingRecord): boolean {
    const top = deps.seqAtViewportTop()
    const curScrollTop = deps.scrollTop?.()
    const curAtBottom = deps.atBottom?.()
    if (curAtBottom !== undefined && curAtBottom !== landing.state.atBottom)
      return false
    if (landing.state.atBottom && landing.state.anchor === undefined) {
      // An anchor-less tail-follow state matches every live-tail scroll height under
      // `sameScrollSpot`, so also require the viewport top and scroll offset to match.
      if (top !== landing.viewportTop)
        return false
      if (
        curScrollTop !== undefined
        && landing.scrollTop !== undefined
        && Math.abs(curScrollTop - landing.scrollTop) > 1
      ) {
        return false
      }
    }
    return untrack(() => sameScrollSpot(landing.state, deps.scrollState()))
  }

  // Clear `lastLanding` as soon as the viewport moves away so subsequent steady-state
  // scrolling reads only the integer-floored `currentSeq()` with zero DOM scrollState reads.
  createEffect(() => {
    const landing = lastLanding()
    if (landing !== undefined && !landingStillValid(landing))
      setLastLanding(undefined)
  })

  const effectiveBaseSeq = createMemo<bigint | undefined>(() => {
    const landing = lastLanding()
    if (landing !== undefined && landingStillValid(landing))
      return landing.seq
    return currentSeq()
  })

  // Auto-clear a recorded Back origin when the reader manually returns to it, while
  // avoiding per-pixel DOM `scrollState()` reads when far from the origin.
  createEffect(() => {
    const saved = origin()
    if (saved === undefined)
      return
    if (saved.atBottom) {
      const curAtBottom = deps.atBottom?.()
      // Always track row-level progress for callers that do not supply `deps.atBottom`.
      void currentSeq()
      if (curAtBottom === false)
        return
      if (untrack(() => returnedToOrigin(saved, deps.scrollState())))
        setOrigin(undefined)
      return
    }
    const anchorSeq = saved.anchor?.seq
    if (anchorSeq === undefined || currentSeq() !== anchorSeq)
      return
    void deps.seqAtViewportTop()
    void deps.scrollTop?.()
    if (untrack(() => returnedToOrigin(saved, deps.scrollState())))
      setOrigin(undefined)
  })

  const canGoBack = createMemo(() => origin() !== undefined)

  async function recordJump(
    seq: bigint,
    place: () => Promise<SeekOutcome>,
    requestedOrigin?: SavedViewportScroll,
    cause: 'visit' | 'cycle' = 'visit',
    recordHistory = true,
  ): Promise<SeekOutcome> {
    const beforeState = deps.scrollState()
    const originBefore = requestedOrigin ?? beforeState
    const candidate = origin() === undefined
      ? originBefore
      : undefined
    const epoch = ++jumpEpoch
    const outcome = await place()
    if (epoch === jumpEpoch && (outcome === 'moved' || outcome === 'unchanged')) {
      const afterState = deps.scrollState()
      if (origin() === undefined && isRecordableOrigin(candidate) && !sameScrollSpot(candidate, afterState))
        setOrigin(candidate)
      if (recordHistory && !sameScrollSpot(originBefore, afterState))
        deps.globalHistory?.onJumpCommitted?.(originBefore, afterState, cause)
      if (afterState !== undefined) {
        setLastLanding({
          seq,
          state: afterState,
          viewportTop: untrack(deps.seqAtViewportTop),
          scrollTop: deps.scrollTop
            ? untrack(deps.scrollTop)
            : undefined,
        })
      }
    }
    return outcome
  }

  async function jumpTo(seq: bigint, options?: JumpOptions, cause: 'visit' | 'cycle' = 'visit'): Promise<boolean> {
    const outcome = await recordJump(seq, () => options?.landing !== undefined
      ? deps.jumpToSeq(seq, options.alignOffsetPx, options.landing)
      : deps.jumpToSeq(seq, options?.alignOffsetPx), options?.origin, cause)
    return outcome === 'moved'
  }

  function jumpToBottom(): void {
    const beforeState = deps.scrollState()
    const leaving = isRecordableOrigin(beforeState) && !(beforeState.atBottom && !beforeState.hasMoreNewer)
    if (origin() === undefined && leaving)
      setOrigin(beforeState)
    if (leaving)
      deps.globalHistory?.onJumpCommitted?.(beforeState, { atBottom: true, hasMoreNewer: false }, 'visit')
    jumpEpoch++
    setLastLanding(undefined)
    deps.scrollToBottom()
  }

  function restoreOrigin(saved: SavedViewportScroll): void {
    jumpEpoch++
    setLastLanding(undefined)
    if (saved.atBottom) {
      deps.scrollToBottom()
      return
    }
    if (saved.anchor?.seq !== undefined) {
      void deps.jumpToAnchor({
        seq: saved.anchor.seq,
        offsetWithinRow: saved.anchor.offsetWithinRow,
      })
    }
  }

  function back(): void {
    const saved = origin()
    if (!saved)
      return
    if (deps.globalHistory?.jumpToExternalOrigin?.()) {
      setOrigin(undefined)
      jumpEpoch++
      setLastLanding(undefined)
      return
    }
    setOrigin(undefined)
    restoreOrigin(saved)
  }

  function clearOrigin(): void {
    setOrigin(undefined)
  }

  function resolveStepTarget(target: StepTarget, direction: -1 | 1): TimelineEntry | undefined {
    const baseSeq = effectiveBaseSeq()
    if (baseSeq === undefined)
      return undefined

    const entries = deps.entries()
    if (entries.length === 0)
      return undefined

    if (direction === 1) {
      const start = lowerBoundBySeq(entries, baseSeq + 1n)
      for (let i = start; i < entries.length; i++) {
        const entry = entries[i]
        if (entry && matchesTarget(entry, target))
          return entry
      }
      if (target === 'error') {
        for (let i = 0; i < start; i++) {
          const entry = entries[i]
          if (entry && matchesTarget(entry, target))
            return entry
        }
      }
      return undefined
    }

    const start = lowerBoundBySeq(entries, baseSeq) - 1
    for (let i = start; i >= 0; i--) {
      const entry = entries[i]
      if (entry && matchesTarget(entry, target))
        return entry
    }
    return undefined
  }

  function step(target: StepTarget, direction: -1 | 1): void {
    const chosen = resolveStepTarget(target, direction)
    if (chosen)
      void jumpTo(chosen.seq, undefined, 'cycle')
  }

  function canStep(target: StepTarget, direction: -1 | 1): boolean {
    if (target === 'prompt') {
      const baseSeq = effectiveBaseSeq()
      if (baseSeq === undefined)
        return false
      const { first, last } = promptEndpoints()
      return direction === 1
        ? last !== undefined && last > baseSeq
        : first !== undefined && first < baseSeq
    }
    return resolveStepTarget(target, direction) !== undefined
  }

  return {
    jumpTo: (seq, options) => jumpTo(seq, options, 'visit'),
    jumpToBottom,
    jumpToLoadedMessage: (seq, place, options) => recordJump(seq, place, undefined, options?.cause ?? 'visit', options?.recordHistory ?? true),
    restoreOrigin,
    back,
    clearOrigin,
    canGoBack,
    step,
    canStep,
    currentSeq,
  }
}
