import type { Accessor } from 'solid-js'
import type { DragReleaseHold } from '../chatScrollRailDragHold'
import type { PreparedGeometry, RailRange, ThumbPx } from '../chatScrollRailGeometry'
import type { TimelineEntry } from './landmark'
import type { LensRow, ScrubCandidates, ScrubGeometry, ScrubLevel, ScrubOrigin, ScrubTarget } from './scrubModel'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { batch, createSignal, getOwner, onCleanup } from 'solid-js'
import { trailingDebounce } from '~/lib/debounce'
import { createRafCoalescer } from '~/lib/rafCoalesce'
import {
  centerAxisFraction,
  centerAxisY,
  contentYForSeq,
  railYToSeq,
  safeSeqNumber,
  seqNumberAtFraction,
} from '../chatScrollRailGeometry'
import { LANDMARK_LANES } from './landmark'
import { seqFraction } from './railLayout'
import {
  countValidEntries,
  fineScrubGain,
  lensRows,
  resolveScrubTarget,
  scrubLevel,
  stepScrubTarget,
} from './scrubModel'

/** Delay (ms) before the lens requests label warm-up for its visible landmark rows. */
export const LENS_WARM_DEBOUNCE_MS = 120

/** Delay (ms) before closing the hover lens after leaving the rail or card across the gutter. */
export const LENS_HOVER_CLOSE_DELAY_MS = 180

/** Pixel delta accumulated from wheel events before stepping one landmark. */
export const LENS_WHEEL_STEP_PX = 40

/** Wheel-line height (px) used to translate line wheel deltas into pixels. */
export const WHEEL_LINE_PX = 16

/** Vertical pointer travel (px) required to exit discrete wheel-stepped press mode back to pixel scrubbing. */
const LENS_STEP_EXIT_DRAG_PX = 3

/** Convert a wheel event's vertical delta into pixels using its `deltaMode`. */
export function wheelDeltaPx(event: WheelEvent, pagePx: number): number {
  const factor = event.deltaMode === 1
    ? WHEEL_LINE_PX
    : event.deltaMode === 2
      ? pagePx
      : 1
  return event.deltaY * factor
}

export interface RailScrubState {
  phase: 'hover' | 'press'
  /** `thumb` for a thumb scrub. `track` for a track scrub and for a hover. */
  kind: 'thumb' | 'track'
  /**
   * The caret (kind `track`) or the centre of the thumb (kind `thumb`), as a
   * fraction of the centre axis of the rail.
   */
  fraction: number
  /**
   * The rail fraction anchoring the lens card vertically. Matches `fraction` on rail hover
   * movement and during active press, and stays fixed during hover wheel-stepping.
   */
  lensFraction: number
  level: ScrubLevel
  target: ScrubTarget
  rows: readonly LensRow[]
}

export interface RailScrubDeps {
  el: () => HTMLElement | undefined
  entries: Accessor<readonly TimelineEntry[]>
  range: Accessor<RailRange>
  railHeightPx: Accessor<number>
  thumbHeightPx: Accessor<number>
  /** The thumb rectangle in rail pixels, or null with no thumb. */
  thumbPx: Accessor<ThumbPx | null>
  prepared: Accessor<PreparedGeometry>
  windowFirstSeq: () => bigint | undefined
  windowLastSeq: () => bigint | undefined
  scrollState: () => SavedViewportScroll | undefined
  previewScrollTo: (top: number) => void
  /** The reader took the view: abandon a seek of an earlier release. */
  onSeekInterrupt: () => void
  /** Jump to `seq`. `origin` is the scroll state captured before the jump (from a press or hover-lens selection). */
  commit: (seq: bigint, origin: SavedViewportScroll | undefined) => Promise<boolean>
  restoreOrigin: (origin: SavedViewportScroll) => void
  /** The hold of the rail. `begin` claims a scrub, `preview(null)` clears a pinned position, `end` frees the scrub, `release` pins the release position until the seek settles. */
  hold: Pick<DragReleaseHold, 'begin' | 'preview' | 'end' | 'release'>
  warmLabels: (seqs: readonly bigint[]) => void
}

export interface RailScrub {
  state: Accessor<RailScrubState | null>
  /** The part that the hold of the last release pins: the thumb or the caret. */
  heldPart: Accessor<'thumb' | 'caret'>
  press: (event: PointerEvent) => void
  hover: (event: PointerEvent) => void
  enter: () => void
  leave: () => void
  selectTarget: (target: ScrubTarget) => void
  stepWheel: (deltaPx: number) => boolean
  cancel: () => void
}

interface ActivePress {
  cancel: () => void
  step: (direction: -1 | 1, cur: RailScrubState) => void
}

function collectLandmarkSeqs(rows: readonly LensRow[]): bigint[] {
  const seqs: bigint[] = []
  for (const row of rows) {
    if (row.target.kind === 'landmark')
      seqs.push(row.target.entry.seq)
  }
  return seqs
}

export function createRailScrub(deps: RailScrubDeps): RailScrub {
  const [state, setState] = createSignal<RailScrubState | null>(null)
  const [heldPart, setHeldPart] = createSignal<'thumb' | 'caret'>('caret')

  let activePress: ActivePress | null = null
  let wheelAccum = 0
  let pendingWarmSeqs: bigint[] = []
  let cachedEntriesSource: readonly TimelineEntry[] | undefined
  let cachedLevel0Entries: readonly TimelineEntry[] = []

  const entriesForLevel = (level: ScrubLevel): readonly TimelineEntry[] => {
    const all = deps.entries()
    if (level === 1)
      return all
    if (all !== cachedEntriesSource) {
      cachedEntriesSource = all
      cachedLevel0Entries = all.filter(entry => LANDMARK_LANES[entry.role] !== 'ambient')
    }
    return cachedLevel0Entries
  }

  const resolveRailHeight = (el?: HTMLElement, rect?: DOMRect): number => {
    const measured = deps.railHeightPx()
    if (measured > 0)
      return measured
    if (rect !== undefined)
      return rect.height
    return el?.getBoundingClientRect().height ?? 0
  }

  const buildSnapshot = (
    kind: 'thumb' | 'track',
    caretPx: number,
    rh: number,
    th: number,
    level: ScrubLevel,
    origin: ScrubOrigin | undefined,
  ) => {
    const range = deps.range()
    const geometry: ScrubGeometry = { range, railHeightPx: rh, thumbHeightPx: th }
    const candidates: ScrubCandidates = {
      entries: entriesForLevel(level),
      origin: kind === 'track'
        ? origin
        : undefined,
    }
    const target: ScrubTarget = kind === 'thumb'
      ? { kind: 'position', seq: railYToSeq(caretPx, rh, th, range) ?? range.minSeq }
      : resolveScrubTarget(caretPx, candidates, geometry)
    const rows = lensRows(target, caretPx, candidates, geometry)
    return { range, target, rows }
  }

  const warmDebounced = trailingDebounce(() => {
    const seqs = pendingWarmSeqs
    pendingWarmSeqs = []
    if (seqs.length > 0)
      deps.warmLabels(seqs)
  }, LENS_WARM_DEBOUNCE_MS)

  const scheduleWarm = (rows: readonly LensRow[]) => {
    const seqs = collectLandmarkSeqs(rows)
    pendingWarmSeqs = seqs
    if (seqs.length === 0) {
      warmDebounced.cancel()
      return
    }
    warmDebounced()
  }

  const cancelWarm = () => {
    pendingWarmSeqs = []
    warmDebounced.cancel()
  }

  const hoverCloseDebounced = trailingDebounce(() => {
    if (activePress !== null || state()?.phase !== 'hover')
      return
    wheelAccum = 0
    cancelWarm()
    setState(null)
  }, LENS_HOVER_CLOSE_DELAY_MS)

  const stepTrackTarget = (
    cur: RailScrubState,
    direction: -1 | 1,
    level: ScrubLevel,
    rh: number,
    th: number,
    origin: ScrubOrigin | undefined,
  ) => {
    const range = deps.range()
    const candidates: ScrubCandidates = {
      entries: entriesForLevel(level),
      origin,
    }
    const entry = stepScrubTarget(cur.target, direction, candidates, range)
    if (entry === null)
      return null
    const geometry: ScrubGeometry = { range, railHeightPx: rh, thumbHeightPx: th }
    const nextFraction = seqFraction(entry.seq, range) ?? cur.fraction
    const nextCaretPx = centerAxisY(nextFraction, rh, th)
    const unchanged = cur.target.kind === 'landmark'
      && cur.target.entry.seq === entry.seq
      && cur.level === level
      && nextFraction === cur.fraction
    return {
      entry,
      nextFraction,
      nextCaretPx,
      unchanged,
      candidates,
      geometry,
    }
  }

  const consumeWheelStep = (deltaPx: number): -1 | 0 | 1 => {
    if (!Number.isFinite(deltaPx) || deltaPx === 0)
      return 0
    if (wheelAccum !== 0 && Math.sign(deltaPx) !== Math.sign(wheelAccum))
      wheelAccum = 0
    wheelAccum += deltaPx
    if (Math.abs(wheelAccum) < LENS_WHEEL_STEP_PX)
      return 0
    const dir: -1 | 1 = wheelAccum > 0
      ? 1
      : -1
    wheelAccum = 0
    return dir
  }

  const hoverCoalescer = createRafCoalescer<{ clientY: number }>((point) => {
    if (activePress !== null)
      return
    const el = deps.el()
    if (!el)
      return
    hoverCloseDebounced.cancel()
    wheelAccum = 0
    const rect = el.getBoundingClientRect()
    const rh = resolveRailHeight(el, rect)
    const th = deps.thumbHeightPx()
    const fraction = centerAxisFraction(point.clientY - rect.top, rh, th)
    const caretPx = centerAxisY(fraction, rh, th)
    const { target, rows } = buildSnapshot('track', caretPx, rh, th, 0, undefined)
    setState({
      phase: 'hover',
      kind: 'track',
      fraction,
      lensFraction: fraction,
      level: 0,
      target,
      rows,
    })
    scheduleWarm(rows)
  })

  const clearHover = (clearState: boolean) => {
    hoverCloseDebounced.cancel()
    wheelAccum = 0
    hoverCoalescer.abort()
    cancelWarm()
    if (clearState)
      setState(null)
  }

  const commitRelease = (
    part: 'thumb' | 'caret',
    fraction: number,
    seq: bigint,
    origin: SavedViewportScroll | undefined,
  ) => {
    setHeldPart(part)
    deps.hold.release(fraction, () => deps.commit(seq, origin))
  }

  const insideWindow = (seqF: number): boolean => {
    const wf = deps.windowFirstSeq()
    const wl = deps.windowLastSeq()
    const first = wf === undefined
      ? null
      : safeSeqNumber(wf)
    const last = wl === undefined
      ? null
      : safeSeqNumber(wl)
    return first !== null && last !== null && seqF >= first && seqF <= last
  }

  const press = (event: PointerEvent) => {
    const el = deps.el()
    if (!el)
      return
    if (!deps.hold.begin())
      return
    clearHover(false)
    const rect = el.getBoundingClientRect()
    const grabThumbHeightPx = deps.thumbHeightPx()
    const initialRailHeightPx = resolveRailHeight(el, rect)
    const pressScrollOrigin = deps.scrollState()
    const rawPressY = event.clientY - rect.top
    // Read the visible thumb BEFORE clearing the release hold so tapping a held thumb still
    // hit-tests as a thumb press rather than falling through to a track scrub.
    const visibleThumbPx = deps.thumbPx()

    // Clear any position still pinned by an earlier release whose seek has not settled.
    deps.hold.preview(null)

    const isThumb = visibleThumbPx !== null
      && rawPressY >= visibleThumbPx.topPx
      && rawPressY <= visibleThumbPx.topPx + visibleThumbPx.heightPx
    const kind: 'thumb' | 'track' = isThumb ? 'thumb' : 'track'

    const clampCaret = (rawY: number, rh: number): { caretPx: number, fraction: number } => {
      const fraction = centerAxisFraction(rawY, rh, grabThumbHeightPx)
      return {
        caretPx: centerAxisY(fraction, rh, grabThumbHeightPx),
        fraction,
      }
    }

    // Freeze the within-thumb grab offset at press so the thumb does not jump to the cursor.
    const initialRawCaretPx = isThumb
      ? visibleThumbPx.topPx + grabThumbHeightPx / 2
      : rawPressY
    const initialPos = clampCaret(initialRawCaretPx, initialRailHeightPx)
    const initialCaretPx = initialPos.caretPx

    const initialRange = deps.range()
    let scrubOrigin: ScrubOrigin | undefined
    if (kind === 'track') {
      // After clearing any release hold above, deps.thumbPx() reflects the actual view thumb.
      const viewThumbPx = deps.thumbPx()
      if (viewThumbPx !== null) {
        const originPx = viewThumbPx.topPx + viewThumbPx.heightPx / 2
        const originSeq = pressScrollOrigin?.anchor?.seq
          ?? railYToSeq(originPx, initialRailHeightPx, grabThumbHeightPx, initialRange)
          ?? initialRange.minSeq
        scrubOrigin = { px: originPx, seq: originSeq }
      }
    }

    let capturedPointerId: number | null = null
    try {
      el.setPointerCapture(event.pointerId)
      capturedPointerId = event.pointerId
    }
    catch {
      deps.hold.end()
      setState(null)
      if (kind === 'track') {
        const { target } = buildSnapshot('track', initialCaretPx, initialRailHeightPx, grabThumbHeightPx, 0, scrubOrigin)
        if (target.kind !== 'origin') {
          const seq = target.kind === 'landmark'
            ? target.entry.seq
            : railYToSeq(initialCaretPx, initialRailHeightPx, grabThumbHeightPx, initialRange)
          if (seq !== null)
            void deps.commit(seq, pressScrollOrigin)
        }
      }
      return
    }

    deps.onSeekInterrupt()

    const pressClientY = event.clientY
    let level: ScrubLevel = 0
    let activeGain = 1
    let anchorCaretPx = initialCaretPx
    let anchorPointerY = pressClientY
    let lastPointerX = event.clientX
    let appliedPointerX = event.clientX
    let lastPointerY = pressClientY
    let steppedEntry: TimelineEntry | null = null
    let thumbMoved = false
    let thumbScrolled = false
    let ended = false

    const computeFineGain = (rh: number) =>
      fineScrubGain(countValidEntries(entriesForLevel(1), deps.range()), rh - grabThumbHeightPx)

    const computePosition = (clientX: number, clientY: number) => {
      const currentRect = el.getBoundingClientRect()
      const rh = resolveRailHeight(el, currentRect)
      const rawCaretPx = anchorCaretPx + (clientY - anchorPointerY) * activeGain
      const { caretPx, fraction } = clampCaret(rawCaretPx, rh)
      const distanceFromRailPx = currentRect.left - clientX
      const nextLevel = scrubLevel(level, distanceFromRailPx)
      const nextGain = nextLevel === 1
        ? computeFineGain(rh)
        : 1
      if (nextLevel !== level || nextGain !== activeGain) {
        level = nextLevel
        activeGain = nextGain
        anchorCaretPx = caretPx
        anchorPointerY = clientY
      }
      return { caretPx, fraction, rh }
    }

    const applyMove = (point: { clientX: number, clientY: number }) => {
      appliedPointerX = point.clientX
      if (steppedEntry !== null && Math.abs(point.clientY - anchorPointerY) < LENS_STEP_EXIT_DRAG_PX) {
        const currentRect = el.getBoundingClientRect()
        const rh = resolveRailHeight(el, currentRect)
        const nextLevel = scrubLevel(level, currentRect.left - point.clientX)
        if (nextLevel === level)
          return
        level = nextLevel
        activeGain = level === 1
          ? computeFineGain(rh)
          : 1
        if (level === 1 || LANDMARK_LANES[steppedEntry.role] !== 'ambient') {
          const range = deps.range()
          const nextFraction = seqFraction(steppedEntry.seq, range) ?? state()?.fraction ?? initialPos.fraction
          const nextCaretPx = centerAxisY(nextFraction, rh, grabThumbHeightPx)
          anchorCaretPx = nextCaretPx
          anchorPointerY = point.clientY
          const geometry: ScrubGeometry = { range, railHeightPx: rh, thumbHeightPx: grabThumbHeightPx }
          const candidates: ScrubCandidates = {
            entries: entriesForLevel(level),
            origin: scrubOrigin,
          }
          const nextTarget: ScrubTarget = { kind: 'landmark', entry: steppedEntry }
          const rows = lensRows(nextTarget, nextCaretPx, candidates, geometry)
          setState({
            phase: 'press',
            kind,
            fraction: nextFraction,
            lensFraction: nextFraction,
            level,
            target: nextTarget,
            rows,
          })
          scheduleWarm(rows)
          return
        }
        steppedEntry = null
        anchorPointerY = point.clientY
      }
      steppedEntry = null
      const { caretPx, fraction, rh } = computePosition(point.clientX, point.clientY)
      const { range, target, rows } = buildSnapshot(kind, caretPx, rh, grabThumbHeightPx, level, scrubOrigin)
      setState({
        phase: 'press',
        kind,
        fraction,
        lensFraction: fraction,
        level,
        target,
        rows,
      })
      scheduleWarm(rows)

      if (kind === 'thumb') {
        if (caretPx !== initialCaretPx || point.clientY !== pressClientY)
          thumbMoved = true
        const seqF = seqNumberAtFraction(fraction, range.minSeq, range.maxSeq)
        if (seqF !== null && insideWindow(seqF)) {
          const cy = contentYForSeq(deps.prepared(), seqF)
          if (cy !== null) {
            thumbScrolled = true
            deps.previewScrollTo(cy)
          }
        }
      }
    }

    const moveCoalescer = createRafCoalescer<{ clientX: number, clientY: number }>(applyMove)

    const onMove = (ev: PointerEvent) => {
      lastPointerX = ev.clientX
      lastPointerY = ev.clientY
      if (kind === 'thumb' && ev.clientY !== pressClientY)
        thumbMoved = true
      moveCoalescer.push({ clientX: ev.clientX, clientY: ev.clientY })
    }

    const releaseCapture = () => {
      if (capturedPointerId === null)
        return
      const id = capturedPointerId
      capturedPointerId = null
      try {
        el.releasePointerCapture?.(id)
      }
      catch {
        // The browser may have already dropped capture.
      }
    }

    const stepPress = (direction: -1 | 1, cur: RailScrubState) => {
      let rh: number
      if (lastPointerX !== appliedPointerX) {
        const currentRect = el.getBoundingClientRect()
        rh = resolveRailHeight(el, currentRect)
        level = scrubLevel(level, currentRect.left - lastPointerX)
        appliedPointerX = lastPointerX
      }
      else {
        rh = resolveRailHeight(el)
      }
      const stepped = stepTrackTarget(cur, direction, level, rh, grabThumbHeightPx, scrubOrigin)
      if (stepped === null)
        return
      moveCoalescer.abort()
      anchorCaretPx = stepped.nextCaretPx
      anchorPointerY = lastPointerY
      activeGain = level === 1
        ? computeFineGain(rh)
        : 1
      steppedEntry = stepped.entry
      if (stepped.unchanged)
        return
      const nextTarget: ScrubTarget = { kind: 'landmark', entry: stepped.entry }
      const rows = lensRows(nextTarget, stepped.nextCaretPx, stepped.candidates, stepped.geometry)
      setState({
        phase: 'press',
        kind: 'track',
        fraction: stepped.nextFraction,
        lensFraction: stepped.nextFraction,
        level,
        target: nextTarget,
        rows,
      })
      scheduleWarm(rows)
    }

    const onPressWheel = (ev: WheelEvent) => {
      ev.preventDefault()
      ev.stopPropagation()
      if (kind !== 'track')
        return
      const pagePx = ev.deltaMode === 2
        ? (resolveRailHeight(el) || LENS_WHEEL_STEP_PX)
        : 0
      stepWheel(wheelDeltaPx(ev, pagePx))
    }

    const pressHandle: ActivePress = {
      cancel: () => abandon(),
      step: stepPress,
    }

    const teardown = () => {
      if (ended)
        return
      ended = true
      if (activePress === pressHandle)
        activePress = null
      moveCoalescer.abort()
      cancelWarm()
      // Detach before releasing pointer capture because releasePointerCapture fires lostpointercapture.
      el.removeEventListener('pointermove', onMove)
      el.removeEventListener('pointerup', finish)
      el.removeEventListener('pointercancel', abandon)
      el.removeEventListener('lostpointercapture', abandon)
      window.removeEventListener('wheel', onPressWheel, { capture: true })
      releaseCapture()
      setState(null)
      deps.hold.end()
    }

    function finish(ev: PointerEvent) {
      if (ended)
        return
      // Batch teardown (`setState(null)`) with `hold.release` so reactive observers
      // (such as the rail's `heldLit` falling-edge check) never see a transient false blip.
      batch(() => {
        const currentStepped = steppedEntry
        const currentFraction = state()?.fraction ?? initialPos.fraction
        teardown()
        if (kind === 'track' && currentStepped !== null && Math.abs(ev.clientY - anchorPointerY) < LENS_STEP_EXIT_DRAG_PX) {
          const releaseFraction = seqFraction(currentStepped.seq, deps.range()) ?? currentFraction
          commitRelease('caret', releaseFraction, currentStepped.seq, pressScrollOrigin)
          return
        }
        const { caretPx, fraction, rh } = computePosition(ev.clientX, ev.clientY)
        const range = deps.range()
        if (kind === 'track') {
          const { target } = buildSnapshot('track', caretPx, rh, grabThumbHeightPx, level, scrubOrigin)
          if (target.kind === 'origin')
            return
          const seq = target.kind === 'landmark'
            ? target.entry.seq
            : railYToSeq(caretPx, rh, grabThumbHeightPx, range)
          if (seq === null)
            return
          commitRelease('caret', fraction, seq, pressScrollOrigin)
          return
        }
        const moved = thumbMoved || caretPx !== initialCaretPx || ev.clientY !== pressClientY
        if (!moved)
          return
        const seq = railYToSeq(caretPx, rh, grabThumbHeightPx, range)
        if (seq === null)
          return
        commitRelease('thumb', fraction, seq, pressScrollOrigin)
      })
    }

    function abandon() {
      const wasLive = !ended
      teardown()
      if (wasLive && kind === 'thumb' && thumbScrolled && pressScrollOrigin !== undefined)
        deps.restoreOrigin(pressScrollOrigin)
    }

    try {
      const initialSnapshot = buildSnapshot(kind, initialCaretPx, initialRailHeightPx, grabThumbHeightPx, 0, scrubOrigin)
      activePress = pressHandle

      el.addEventListener('pointermove', onMove)
      el.addEventListener('pointerup', finish)
      el.addEventListener('pointercancel', abandon)
      el.addEventListener('lostpointercapture', abandon)
      window.addEventListener('wheel', onPressWheel, { capture: true, passive: false })

      setState({
        phase: 'press',
        kind,
        fraction: initialPos.fraction,
        lensFraction: initialPos.fraction,
        level: 0,
        target: initialSnapshot.target,
        rows: initialSnapshot.rows,
      })
      scheduleWarm(initialSnapshot.rows)
    }
    catch (err) {
      teardown()
      throw err
    }
  }

  const hover = (event: PointerEvent) => {
    if (activePress !== null)
      return
    hoverCoalescer.push({ clientY: event.clientY })
  }

  const enter = () => {
    hoverCloseDebounced.cancel()
    if (state()?.phase === 'hover') {
      hoverCoalescer.abort()
      if (pendingWarmSeqs.length > 0)
        warmDebounced()
    }
  }

  const leave = () => {
    if (activePress !== null)
      return
    hoverCoalescer.abort()
    if (state()?.phase !== 'hover') {
      clearHover(true)
      return
    }
    // Pause pending label warm-up while crossing the gutter so brushing past the rail triggers no RPC.
    warmDebounced.cancel()
    hoverCloseDebounced()
  }

  const selectTarget = (target: ScrubTarget) => {
    const cur = state()
    if (activePress !== null || cur?.phase !== 'hover')
      return
    if (target.kind === 'origin')
      return
    const seq = target.kind === 'landmark'
      ? target.entry.seq
      : target.seq
    const fraction = seqFraction(seq, deps.range()) ?? cur.fraction
    // Capture scroll origin before onSeekInterrupt mutates readerPlace / follow state.
    const origin = deps.scrollState()
    batch(() => {
      clearHover(true)
      deps.onSeekInterrupt()
      commitRelease('caret', fraction, seq, origin)
    })
  }

  function stepWheel(deltaPx: number): boolean {
    const cur = state()
    if (cur === null || cur.kind !== 'track')
      return false
    const dir = consumeWheelStep(deltaPx)
    if (dir === 0)
      return true
    if (activePress !== null) {
      activePress.step(dir, cur)
      return true
    }
    hoverCoalescer.abort()
    const rh = resolveRailHeight(deps.el())
    const th = deps.thumbHeightPx()
    const stepped = stepTrackTarget(cur, dir, cur.level, rh, th, undefined)
    if (stepped !== null && !stepped.unchanged) {
      const nextTarget: ScrubTarget = { kind: 'landmark', entry: stepped.entry }
      const rows = lensRows(nextTarget, stepped.nextCaretPx, stepped.candidates, stepped.geometry)
      setState({
        ...cur,
        fraction: stepped.nextFraction,
        target: nextTarget,
        rows,
      })
      scheduleWarm(rows)
    }
    return true
  }

  const cancel = () => {
    if (activePress !== null) {
      hoverCloseDebounced.cancel()
      wheelAccum = 0
      hoverCoalescer.abort()
      activePress.cancel()
      return
    }
    clearHover(true)
  }

  if (getOwner())
    onCleanup(cancel)

  return {
    state,
    heldPart,
    press,
    hover,
    enter,
    leave,
    selectTarget,
    stepWheel,
    cancel,
  }
}
