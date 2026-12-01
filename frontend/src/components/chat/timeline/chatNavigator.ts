import type { Accessor } from 'solid-js'
import type { TimelineEntry } from './landmark'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { createMemo, createSignal } from 'solid-js'
import { lowerBoundBySeq } from '~/lib/binarySearch'
import { LANDMARK_LANES } from './landmark'

export type StepTarget = 'prompt' | 'attention' | 'error'
export type SeekLanding = 'nearest' | 'at-or-after'

export interface JumpOptions {
  /** The place that Back returns to. Default: the scroll state at the call. */
  origin?: SavedViewportScroll
  /** The distance of the row top below the top of the view. Default: ROW_ALIGN_OFFSET_PX. */
  alignOffsetPx?: number
  /** How to pick the loaded row when the exact seq is absent. Default: 'nearest'. */
  landing?: SeekLanding
}

export interface ChatNavigatorDeps {
  entries: Accessor<readonly TimelineEntry[]>
  /** The fractional sequence at the aligned top of the view, or null with no loaded row. */
  seqAtViewportTop: Accessor<number | null>
  scrollState: () => SavedViewportScroll | undefined
  jumpToSeq: (seq: bigint, alignOffsetPx?: number, landing?: SeekLanding) => Promise<boolean>
  jumpToAnchor: (anchor: { seq: bigint, offsetWithinRow: number }) => Promise<boolean>
  scrollToBottom: () => void
}

export interface ChatNavigator {
  /** Land on `seq`. Records the origin when none is recorded. */
  jumpTo: (seq: bigint, options?: JumpOptions) => Promise<boolean>
  /** Put the view back at `origin`. Records nothing. */
  restoreOrigin: (origin: SavedViewportScroll) => void
  /** Return to the recorded origin and forget it. */
  back: () => void
  canGoBack: Accessor<boolean>
  dismissBack: () => void
  /** Land on the nearest entry of `target` in `direction`. */
  step: (target: StepTarget, direction: -1 | 1) => void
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

/**
 * The one place that moves the chat view for a landmark: tracks Back origin,
 * handles stepping between prompts / attention landmarks / errors, and derives currentSeq.
 */
export function createChatNavigator(deps: ChatNavigatorDeps): ChatNavigator {
  const [origin, setOrigin] = createSignal<SavedViewportScroll | undefined>(undefined)

  let lastLanding: { seq: bigint, state: SavedViewportScroll | undefined } | undefined
  let jumpEpoch = 0

  const currentSeq = createMemo<bigint | undefined>(() => {
    const seq = deps.seqAtViewportTop()
    if (seq === null || !Number.isFinite(seq))
      return undefined
    return BigInt(Math.floor(seq))
  })

  const canGoBack = createMemo(() => origin() !== undefined)

  async function jumpTo(seq: bigint, options?: JumpOptions): Promise<boolean> {
    const beforeState = deps.scrollState()
    const candidate = origin() === undefined
      ? (options?.origin ?? beforeState)
      : undefined
    const epoch = ++jumpEpoch
    const moved = options?.landing !== undefined
      ? await deps.jumpToSeq(seq, options.alignOffsetPx, options.landing)
      : await deps.jumpToSeq(seq, options?.alignOffsetPx)
    if (epoch === jumpEpoch) {
      const afterState = deps.scrollState()
      if (moved) {
        if (origin() === undefined && isRecordableOrigin(candidate))
          setOrigin(candidate)
        lastLanding = { seq, state: afterState }
      }
      else if (sameScrollSpot(beforeState, afterState)) {
        // A live thumb-drag preview can already place the viewport on the exact target
        // scrollTop before release, so `jumpToSeq` reports `moved = false` even though the
        // view moved away from the caller's pre-drag `options.origin`.
        if (origin() === undefined && isRecordableOrigin(candidate) && !sameScrollSpot(candidate, afterState))
          setOrigin(candidate)
        lastLanding = { seq, state: afterState }
      }
    }
    return moved
  }

  function restoreOrigin(saved: SavedViewportScroll): void {
    jumpEpoch++
    lastLanding = undefined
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
    setOrigin(undefined)
    restoreOrigin(saved)
  }

  function dismissBack(): void {
    setOrigin(undefined)
  }

  function step(target: StepTarget, direction: -1 | 1): void {
    const baseSeq = lastLanding !== undefined && sameScrollSpot(lastLanding.state, deps.scrollState())
      ? lastLanding.seq
      : currentSeq()
    if (baseSeq === undefined)
      return

    const matching = deps.entries().filter(entry => matchesTarget(entry, target))
    if (matching.length === 0)
      return

    let chosen: TimelineEntry | undefined
    if (direction === 1) {
      const idx = lowerBoundBySeq(matching, baseSeq + 1n)
      if (idx < matching.length)
        chosen = matching[idx]
      else if (target === 'error')
        chosen = matching[0]
    }
    else {
      const idx = lowerBoundBySeq(matching, baseSeq) - 1
      if (idx >= 0)
        chosen = matching[idx]
    }

    if (chosen)
      void jumpTo(chosen.seq)
  }

  return {
    jumpTo,
    restoreOrigin,
    back,
    canGoBack,
    dismissBack,
    step,
    currentSeq,
  }
}
