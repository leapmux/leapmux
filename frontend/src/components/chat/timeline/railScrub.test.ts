import type { PreparedGeometry, RailRange, ThumbPx } from '../chatScrollRailGeometry'
import type { TimelineEntry } from './landmark'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createManualFrames } from '~/test-support/manualFrames'
import { pointerEvent } from '~/test-support/pointer'
import { makeTimelineEntry, prepOf } from '../chatScrollRail.testkit'
import { createDragReleaseHold } from '../chatScrollRailDragHold'
import { centerAxisY } from '../chatScrollRailGeometry'
import { railYOfSeq, seqFraction } from './railLayout'
import {
  createRailScrub,
  LENS_HOVER_CLOSE_DELAY_MS,
  LENS_WARM_DEBOUNCE_MS,
  LENS_WHEEL_STEP_PX,
  WHEEL_LINE_PX,
  wheelDeltaPx,
} from './railScrub'

let frames!: ReturnType<typeof createManualFrames>
const activeDisposers: (() => void)[] = []

beforeEach(() => {
  frames = createManualFrames()
  vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
  vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
})

afterEach(() => {
  while (activeDisposers.length > 0)
    activeDisposers.pop()!()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function flushRaf() {
  frames.runFrames()
}

function makeEntry(seq: bigint, role: TimelineEntry['role'] = 'prompt'): TimelineEntry {
  return makeTimelineEntry(seq, role)
}

function makePointerEvent(
  type: string,
  opts: { clientX?: number, clientY?: number, pointerId?: number } = {},
): PointerEvent {
  return pointerEvent(type, {
    x: opts.clientX ?? 200,
    y: opts.clientY ?? 0,
    pointerId: opts.pointerId ?? 1,
  })
}

function setup(opts: {
  entries?: TimelineEntry[]
  range?: RailRange
  railHeightPx?: number
  thumbHeightPx?: number
  thumbPx?: ThumbPx | null
  windowSeqs?: bigint[]
  scrollState?: SavedViewportScroll
  rectLeft?: number
  rectTop?: number
  commitImpl?: (seq: bigint, origin: SavedViewportScroll | undefined) => Promise<boolean>
} = {}) {
  const railHeightPx = opts.railHeightPx ?? 400
  const thumbHeightPx = opts.thumbHeightPx ?? 24
  const rectLeft = opts.rectLeft ?? 200
  const rectTop = opts.rectTop ?? 0
  const el = document.createElement('div')
  el.setPointerCapture = vi.fn()
  el.releasePointerCapture = vi.fn()
  el.getBoundingClientRect = vi.fn(() => ({
    left: rectLeft,
    top: rectTop,
    right: rectLeft + 20,
    bottom: rectTop + railHeightPx,
    width: 20,
    height: railHeightPx,
    x: rectLeft,
    y: rectTop,
    toJSON: () => ({}),
  }) as DOMRect)

  const windowSeqs = opts.windowSeqs ?? [
    20n,
    21n,
    22n,
    23n,
    24n,
    25n,
    26n,
    27n,
    28n,
    29n,
    30n,
  ]
  const [entries, setEntries] = createSignal<readonly TimelineEntry[]>(opts.entries ?? [
    makeEntry(10n, 'prompt'),
    makeEntry(50n, 'turn-waiting'),
    makeEntry(90n, 'prompt'),
  ])
  const [range, setRange] = createSignal<RailRange>(opts.range ?? { minSeq: 1n, maxSeq: 100n })
  const [thumbPx, setThumbPx] = createSignal<ThumbPx | null>(
    opts.thumbPx === undefined
      ? { topPx: 300, heightPx: thumbHeightPx }
      : opts.thumbPx,
  )
  const [prepared, setPrepared] = createSignal<PreparedGeometry>(prepOf(windowSeqs))
  const scrollOrigin: SavedViewportScroll = opts.scrollState ?? {
    anchor: { id: 'm0', offsetWithinRow: 12, seq: 80n },
    atBottom: false,
    hasMoreNewer: true,
  }

  const previewScrollTo = vi.fn()
  const onSeekInterrupt = vi.fn()
  const commit = vi.fn(opts.commitImpl ?? (async () => true))
  const restoreOrigin = vi.fn()
  const warmLabels = vi.fn()

  let dispose!: () => void
  let hold!: ReturnType<typeof createDragReleaseHold>
  let scrub!: ReturnType<typeof createRailScrub>

  createRoot((d) => {
    dispose = d
    activeDisposers.push(d)
    hold = createDragReleaseHold()
    scrub = createRailScrub({
      el: () => el,
      entries,
      range,
      railHeightPx: () => railHeightPx,
      thumbHeightPx: () => thumbHeightPx,
      thumbPx,
      prepared,
      windowFirstSeq: () => prepared().geo.items[0]?.seq,
      windowLastSeq: () => prepared().geo.items.at(-1)?.seq,
      scrollState: () => scrollOrigin,
      previewScrollTo,
      onSeekInterrupt,
      commit,
      restoreOrigin,
      hold,
      warmLabels,
    })
  })

  return {
    el,
    scrub,
    hold,
    scrollOrigin,
    railHeightPx,
    thumbHeightPx,
    setEntries,
    setRange,
    setThumbPx,
    setPrepared,
    previewScrollTo,
    onSeekInterrupt,
    commit,
    restoreOrigin,
    warmLabels,
    dispose,
  }
}

describe('wheelDeltaPx', () => {
  it('converts pixel, line, and page wheel deltas into pixels', () => {
    expect(wheelDeltaPx(new WheelEvent('wheel', { deltaY: 40, deltaMode: 0 }), 400)).toBe(40)
    expect(wheelDeltaPx(new WheelEvent('wheel', { deltaY: 3, deltaMode: 1 }), 400)).toBe(3 * WHEEL_LINE_PX)
    expect(wheelDeltaPx(new WheelEvent('wheel', { deltaY: 1, deltaMode: 2 }), 400)).toBe(400)
  })
})

describe('createRailScrub', () => {
  describe('track scrub', () => {
    it('sets the caret at the pointer with kind track and calls no scroll and no commit on press', () => {
      const ctx = setup()
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100 }))
      const st = ctx.scrub.state()
      expect(st).not.toBeNull()
      expect(st?.phase).toBe('press')
      expect(st?.kind).toBe('track')
      expect(centerAxisY(st!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(100, 3)
      expect(ctx.previewScrollTo).not.toHaveBeenCalled()
      expect(ctx.commit).not.toHaveBeenCalled()
      expect(ctx.onSeekInterrupt).toHaveBeenCalledTimes(1)
      ctx.dispose()
    })

    it('changes the caret and rows on move without scrolling', () => {
      const ctx = setup()
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 50 }))
      const before = ctx.scrub.state()!
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 200 }))
      flushRaf()
      const after = ctx.scrub.state()!
      expect(after.fraction).toBeGreaterThan(before.fraction)
      expect(after.rows.length).toBeGreaterThan(0)
      expect(ctx.previewScrollTo).not.toHaveBeenCalled()
      ctx.dispose()
    })

    it('commits the landmark seq with press origin on release over a landmark and holds the caret', () => {
      const ctx = setup()
      // seq 50 in [1..100] has y = centerAxisY((49.5)/100, 400, 24) = 12 + 0.495 * 376 = 198.12
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 198 }))
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 198 }))

      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit).toHaveBeenCalledWith(50n, ctx.scrollOrigin)
      expect(ctx.scrub.heldPart()).toBe('caret')
      expect(ctx.hold.fraction()).not.toBeNull()
      expect(ctx.scrub.state()).toBeNull()
      ctx.dispose()
    })

    it('commits the position seq when no candidate is in reach', () => {
      const ctx = setup({
        entries: [
          makeEntry(1n, 'prompt'),
        ],
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 200 }))
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 200 }))

      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit.mock.calls[0]![0]).toBe(51n)
      expect(ctx.commit.mock.calls[0]![1]).toBe(ctx.scrollOrigin)
      expect(ctx.scrub.heldPart()).toBe('caret')
      ctx.dispose()
    })

    it('commits nothing and frees the hold when released within 10 px of the press thumb centre', () => {
      // Thumb is at topPx=300, heightPx=24 -> centre is 312.
      const ctx = setup()
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 318 }))
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'origin' })

      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 318 }))
      expect(ctx.commit).not.toHaveBeenCalled()
      expect(ctx.hold.fraction()).toBeNull()
      // Hold was freed: a new press can begin.
      expect(ctx.hold.begin()).toBe(true)
      ctx.hold.end()
      ctx.dispose()
    })

    it('ends with no commit and no restore on pointercancel and lostpointercapture', () => {
      for (const evType of ['pointercancel', 'lostpointercapture'] as const) {
        const ctx = setup()
        ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100 }))
        ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 150 }))
        flushRaf()
        ctx.el.dispatchEvent(makePointerEvent(evType, { clientX: 205, clientY: 150 }))

        expect(ctx.commit).not.toHaveBeenCalled()
        expect(ctx.restoreOrigin).not.toHaveBeenCalled()
        expect(ctx.scrub.state()).toBeNull()
        expect(ctx.hold.fraction()).toBeNull()
        ctx.dispose()
      }
    })

    it('scales level-1 fine gain down on dense entries', () => {
      const entries = Array.from({ length: 600 }, (_, i) => makeEntry(BigInt(i + 1), 'prompt'))
      const ctx = setup({
        entries,
        range: { minSeq: 1n, maxSeq: 600n },
        railHeightPx: 624,
        thumbHeightPx: 24,
        thumbPx: { topPx: 0, heightPx: 24 },
        rectLeft: 200,
      })

      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 300 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 300 }))
      flushRaf()
      expect(ctx.scrub.state()?.level).toBe(1)

      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 332 }))
      flushRaf()
      // 600 entries over 600 px travel -> gain = (600 / 600) / 16 = 0.0625 -> 32 * 0.0625 = 2 px.
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(302, 3)
      ctx.dispose()
    })

    it('steps via window wheel during off-rail fine scrub, re-anchors drag, and commits the stepped entry', () => {
      const entries = [10n, 30n, 50n, 70n, 90n].map(seq => makeEntry(seq, 'prompt'))
      const range = { minSeq: 1n, maxSeq: 100n }
      const ctx = setup({ entries, range, rectLeft: 200 })
      const y10 = railYOfSeq(10n, range, ctx.railHeightPx, ctx.thumbHeightPx)!
      const y30 = railYOfSeq(30n, range, ctx.railHeightPx, ctx.thumbHeightPx)!

      // Enter level 1 horizontally first so anchorPointerY stays at y10 during the later vertical move.
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 }))
      flushRaf()
      expect(ctx.scrub.state()?.level).toBe(1)

      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 + 10 }))
      flushRaf()

      const beforeTarget = ctx.scrub.state()!.target
      expect(beforeTarget).toEqual({ kind: 'landmark', entry: entries[0] })
      const wheel = new WheelEvent('wheel', { deltaY: 100, cancelable: true })
      window.dispatchEvent(wheel)

      expect(wheel.defaultPrevented).toBe(true)
      const stepped = ctx.scrub.state()!
      expect(stepped.target).toEqual({ kind: 'landmark', entry: entries[1] })
      expect(stepped.rows.some(r => r.target.kind === 'origin')).toBe(true)

      // Release at the moved clientY commits the stepped entry; the second press below verifies re-anchoring.
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 120, clientY: y10 + 10 }))
      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit).toHaveBeenCalledWith(30n, ctx.scrollOrigin)

      // A vertical pointermove after a press wheel step shifts the caret relative to the stepped landmark's y.
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 }))
      flushRaf()
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 + 10 }))
      flushRaf()
      window.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, cancelable: true }))
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[1] })

      // +16 px vertical travel in level 1 (gain 0.125) moves caret +2 px from y30.
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 + 26 }))
      flushRaf()
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(y30 + 2, 3)

      // Horizontal-only jitter within the same level after a wheel step preserves steppedEntry.
      window.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, cancelable: true }))
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[2] })
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 110, clientY: y10 + 26 }))
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[2] })

      // Releasing removes the capture-phase window wheel listener so later wheel events pass through.
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 110, clientY: y10 + 26 }))
      expect(ctx.commit).toHaveBeenCalledTimes(2)
      expect(ctx.commit).toHaveBeenLastCalledWith(50n, ctx.scrollOrigin)
      const afterReleaseWheel = new WheelEvent('wheel', { deltaY: 100, cancelable: true })
      window.dispatchEvent(afterReleaseWheel)
      expect(afterReleaseWheel.defaultPrevented).toBe(false)
      ctx.dispose()
    })

    it('steps from scrubOrigin.seq when wheel-stepping from the origin target', () => {
      const entries = [10n, 30n, 50n, 70n, 90n].map(seq => makeEntry(seq, 'prompt'))
      // Default thumb is topPx=300, heightPx=24 (centre 312); scrollOrigin.anchor.seq is 80n.
      const ctx = setup({ entries })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 60 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 312 }))
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'origin' })

      expect(ctx.scrub.stepWheel(100)).toBe(true)
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[4] })
      ctx.dispose()
    })

    it('aborts a queued pointermove rAF when stepWheel runs during track press', () => {
      const entries = [10n, 30n, 50n, 70n, 90n].map(seq => makeEntry(seq, 'prompt'))
      const ctx = setup({ entries })
      const y10 = railYOfSeq(10n, { minSeq: 1n, maxSeq: 100n }, ctx.railHeightPx, ctx.thumbHeightPx)!
      const y90 = railYOfSeq(90n, { minSeq: 1n, maxSeq: 100n }, ctx.railHeightPx, ctx.thumbHeightPx)!

      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: y90 }))
      // Do not flush rAF before wheel-stepping.
      expect(ctx.scrub.stepWheel(100)).toBe(true)
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[1] })

      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[1] })
      ctx.dispose()
    })

    it('commits a wheel-stepped landmark that shares scrubOrigin.px even after an unflushed off-rail horizontal move', () => {
      const entries = [10n, 30n, 50n, 70n, 90n].map(seq => makeEntry(seq, 'prompt'))
      const y50 = railYOfSeq(50n, { minSeq: 1n, maxSeq: 100n }, 400, 24)!
      const y30 = railYOfSeq(30n, { minSeq: 1n, maxSeq: 100n }, 400, 24)!

      // Case 1: unflushed horizontal move across the level-1 threshold before wheel-stepping onto 50n.
      const ctx1 = setup({
        entries,
        thumbPx: { topPx: y50 - 12, heightPx: 24 },
        rectLeft: 200,
      })
      ctx1.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y30 }))
      ctx1.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y30 }))
      expect(ctx1.scrub.stepWheel(100)).toBe(true)
      expect(ctx1.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[2] })

      ctx1.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 120, clientY: y30 }))
      expect(ctx1.commit).toHaveBeenCalledTimes(1)
      expect(ctx1.commit).toHaveBeenCalledWith(50n, ctx1.scrollOrigin)
      ctx1.dispose()

      // Case 2: press near 10n, step onto 50n (which shares scrubOrigin.px), release at same clientY.
      const y10 = railYOfSeq(10n, { minSeq: 1n, maxSeq: 100n }, 400, 24)!
      const ctx2 = setup({
        entries,
        thumbPx: { topPx: y50 - 12, heightPx: 24 },
      })
      ctx2.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      expect(ctx2.scrub.stepWheel(100)).toBe(true)
      expect(ctx2.scrub.stepWheel(100)).toBe(true)
      expect(ctx2.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[2] })

      ctx2.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: y10 }))
      expect(ctx2.commit).toHaveBeenCalledTimes(1)
      expect(ctx2.commit).toHaveBeenCalledWith(50n, ctx2.scrollOrigin)
      ctx2.dispose()
    })
  })

  describe('thumb scrub', () => {
    it('keeps the grab offset on thumb press and live-scrolls inside the window on each frame', () => {
      // Window is seqs 20..30 over range 1..100.
      // Thumb at topPx=80, heightPx=24 -> centre at 92. Press near bottom edge of thumb: clientY=100 (offset=20).
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100 }))
      const st = ctx.scrub.state()!
      expect(st.kind).toBe('thumb')
      // Thumb centre stayed at 92 (no jump-on-grab).
      expect(centerAxisY(st.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(92, 3)
      expect(ctx.previewScrollTo).not.toHaveBeenCalled()

      // Move +10px -> thumb centre moves to 102 -> seq ~24.7 (inside window 20..30).
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 110 }))
      flushRaf()
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(102, 3)
      expect(ctx.previewScrollTo).toHaveBeenCalledTimes(1)
      ctx.dispose()
    })

    it('moves the thumb outside the window without scrolling further or fetching', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      // Move way down to y=350 (seq ~90, outside window 20..30).
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 350 }))
      flushRaf()
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(350, 3)
      expect(ctx.previewScrollTo).not.toHaveBeenCalled()
      expect(ctx.commit).not.toHaveBeenCalled()
      expect(ctx.onSeekInterrupt).toHaveBeenCalledTimes(1)
      ctx.dispose()
    })

    it('commits the seq at the thumb centre with press origin on release after move and holds thumb', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 200 }))
      flushRaf()
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 200 }))

      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit).toHaveBeenCalledWith(51n, ctx.scrollOrigin)
      expect(ctx.scrub.heldPart()).toBe('thumb')
      expect(ctx.hold.fraction()).not.toBeNull()
      ctx.dispose()
    })

    it('still commits when a thumb scrub moves and releases within 10 px of the start', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 96 }))
      flushRaf()
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 96 }))

      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.scrub.heldPart()).toBe('thumb')
      ctx.dispose()
    })

    it('commits nothing on a thumb press and release with no move', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 92 }))

      expect(ctx.commit).not.toHaveBeenCalled()
      expect(ctx.hold.fraction()).toBeNull()
      ctx.dispose()
    })

    it('restores press origin on pointercancel after scrolling and restores nothing before any scroll', () => {
      // Case 1: pointercancel before any scroll
      const ctx1 = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx1.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx1.el.dispatchEvent(makePointerEvent('pointercancel', { clientX: 205, clientY: 92 }))
      expect(ctx1.restoreOrigin).not.toHaveBeenCalled()
      ctx1.dispose()

      // Case 2: pointercancel after scrolling inside window
      const ctx2 = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx2.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx2.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 100 }))
      flushRaf()
      expect(ctx2.previewScrollTo).toHaveBeenCalled()
      ctx2.el.dispatchEvent(makePointerEvent('pointercancel', { clientX: 205, clientY: 100 }))
      expect(ctx2.restoreOrigin).toHaveBeenCalledTimes(1)
      expect(ctx2.restoreOrigin).toHaveBeenCalledWith(ctx2.scrollOrigin)
      ctx2.dispose()
    })

    it('calls previewScrollTo(0) when moving to the first loaded row', () => {
      const ctx = setup({
        range: { minSeq: 1n, maxSeq: 10n },
        windowSeqs: [
          1n,
          2n,
          3n,
          4n,
          5n,
          6n,
          7n,
          8n,
          9n,
          10n,
        ],
        thumbPx: { topPx: 100, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 112 }))
      // Move to top of rail -> fraction 0 -> seq 1 (first loaded row) -> contentY 0.
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 12 }))
      flushRaf()
      expect(ctx.previewScrollTo).toHaveBeenCalledWith(0)
      ctx.dispose()
    })

    it('moves the thumb and scrolls nothing when range exceeds safe numbers', () => {
      const huge = BigInt(Number.MAX_SAFE_INTEGER) + 100n
      const ctx = setup({
        range: { minSeq: huge, maxSeq: huge + 50n },
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 200 }))
      flushRaf()
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(200, 3)
      expect(ctx.previewScrollTo).not.toHaveBeenCalled()
      ctx.dispose()
    })

    it('suppresses window wheel events and ignores stepWheel during a thumb press', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      const fractionBefore = ctx.scrub.state()!.fraction

      expect(ctx.scrub.stepWheel(100)).toBe(false)
      const wheel = new WheelEvent('wheel', { deltaY: 120, cancelable: true })
      window.dispatchEvent(wheel)

      expect(wheel.defaultPrevented).toBe(true)
      expect(ctx.scrub.state()!.fraction).toBe(fractionBefore)
      expect(ctx.previewScrollTo).not.toHaveBeenCalled()
      ctx.dispose()
    })
  })

  describe('shared rules', () => {
    it('raises level at 64 px left of rail keeping the caret, then moves caret 1 px per 8 px of travel', () => {
      const ctx = setup({ rectLeft: 200 })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100 }))
      expect(ctx.scrub.state()?.level).toBe(0)

      // 64 px left of rect.left (200 - 64 = 136)
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 100 }))
      flushRaf()
      expect(ctx.scrub.state()?.level).toBe(1)
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(100, 3)

      // Next 8 px of vertical pointer travel move caret by 1 px
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 108 }))
      flushRaf()
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(101, 3)
      ctx.dispose()
    })

    it('coalesces several moves inside one frame into one update using the last position', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 96 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 100 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 106 }))
      flushRaf()

      expect(ctx.previewScrollTo).toHaveBeenCalledTimes(1)
      expect(centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)).toBeCloseTo(106, 3)
      ctx.dispose()
    })

    it('uses the pointerup position on release when no pointermove reported it', () => {
      const ctx = setup({
        entries: [],
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      // Press on thumb at y=92, release directly at y=200 with no pointermove.
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 200 }))
      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit.mock.calls[0]![0]).toBe(51n)
      ctx.dispose()
    })

    it('reads the updated range on moves after the range grows', () => {
      const ctx = setup({
        entries: [],
        range: { minSeq: 1n, maxSeq: 100n },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 200 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 200 }))
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'position', seq: 51n })

      ctx.setRange({ minSeq: 1n, maxSeq: 200n })
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 200 }))
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'position', seq: 101n })
      ctx.dispose()
    })

    it('falls back to a single-tap jump with no state or listeners when setPointerCapture throws on track', () => {
      const ctx = setup()
      ctx.el.setPointerCapture = vi.fn(() => {
        throw new Error('capture failed')
      })
      const addSpy = vi.spyOn(ctx.el, 'addEventListener')
      // seq 50 in [1..100] has y = 198.12 (track press away from thumb at 300..324).
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 198 }))
      expect(ctx.scrub.state()).toBeNull()
      expect(addSpy).not.toHaveBeenCalled()
      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit).toHaveBeenCalledWith(50n, ctx.scrollOrigin)
      // Hold was freed.
      expect(ctx.hold.begin()).toBe(true)
      ctx.hold.end()
      ctx.dispose()
    })

    it('runs release once when releasePointerCapture synchronously fires lostpointercapture', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.el.releasePointerCapture = vi.fn(() => {
        ctx.el.dispatchEvent(makePointerEvent('lostpointercapture', { clientX: 205, clientY: 200 }))
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 100 }))
      flushRaf()
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 100 }))

      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.restoreOrigin).not.toHaveBeenCalled()
      ctx.dispose()
    })

    it('ignores a second press while a scrub is live', () => {
      const ctx = setup()
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100, pointerId: 1 }))
      const firstFraction = ctx.scrub.state()!.fraction
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 250, pointerId: 2 }))
      expect(ctx.scrub.state()!.fraction).toBe(firstFraction)
      expect(ctx.el.setPointerCapture).toHaveBeenCalledTimes(1)
      ctx.dispose()
    })

    it('clears an unsettled hold fraction on a new press and leaves it null if that press commits nothing', () => {
      const never = new Promise<boolean>(() => {})
      const ctx = setup({
        commitImpl: () => never,
      })

      // First scrub releases on a landmark -> hold pins the release fraction forever.
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 198 }))
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 198 }))
      expect(ctx.hold.fraction()).not.toBeNull()

      // Second press on the thumb, then release with no move -> commits nothing, fraction stays null.
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 312 }))
      expect(ctx.hold.fraction()).toBeNull()
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 312 }))
      expect(ctx.hold.fraction()).toBeNull()
      ctx.dispose()
    })

    it('sets hover state of phase hover and kind track with no origin row, and leave clears it', () => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      const ctx = setup()
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 312 }))
      flushRaf()
      const st = ctx.scrub.state()!
      expect(st.phase).toBe('hover')
      expect(st.kind).toBe('track')
      expect(st.rows.some(r => r.target.kind === 'origin')).toBe(false)

      ctx.scrub.leave()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS - 1)
      expect(ctx.scrub.state()).not.toBeNull()

      vi.advanceTimersByTime(1)
      expect(ctx.scrub.state()).toBeNull()
      ctx.dispose()
    })

    it('warms the labels of lens rows once after a 120 ms rest of the caret', () => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      const ctx = setup()
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      expect(ctx.warmLabels).not.toHaveBeenCalled()

      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS - 1)
      expect(ctx.warmLabels).not.toHaveBeenCalled()

      vi.advanceTimersByTime(1)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(1)
      expect(ctx.warmLabels.mock.calls[0]![0]).toContain(50n)
      ctx.dispose()
    })

    it('treats cancel after a release as a no-op', () => {
      const ctx = setup({
        thumbPx: { topPx: 80, heightPx: 24 },
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 92 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: 100 }))
      flushRaf()
      ctx.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: 100 }))
      const heldBefore = ctx.hold.fraction()
      expect(heldBefore).not.toBeNull()

      ctx.scrub.cancel()
      expect(ctx.restoreOrigin).not.toHaveBeenCalled()
      expect(ctx.hold.fraction()).toBe(heldBefore)
      ctx.dispose()
    })
  })

  describe('hover', () => {
    it('keeps the hover lens open across the bridge timer, deduplicates leave timers, and cancels on enter, press, or cancel', () => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      const ctx = setup()

      // leave() when state is null clears immediately without scheduling a timer.
      const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout')
      ctx.scrub.leave()
      expect(setTimeoutSpy).not.toHaveBeenCalled()
      setTimeoutSpy.mockRestore()

      // Hover opens the lens; leave starts the hover-bridge timer.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      expect(ctx.scrub.state()?.phase).toBe('hover')

      ctx.scrub.leave()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS - 1)
      expect(ctx.scrub.state()?.phase).toBe('hover')

      // enter() cancels the close timer.
      ctx.scrub.enter()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS * 2)
      expect(ctx.scrub.state()?.phase).toBe('hover')

      // Double leave() (card then rail) followed by enter() leaves no leaked first timer.
      ctx.scrub.leave()
      vi.advanceTimersByTime(50)
      ctx.scrub.leave()
      ctx.scrub.enter()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS * 2)
      expect(ctx.scrub.state()?.phase).toBe('hover')

      // Leaving without re-entering closes after LENS_HOVER_CLOSE_DELAY_MS.
      ctx.scrub.leave()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS)
      expect(ctx.scrub.state()).toBeNull()

      // press() cancels a pending close timer explicitly (flush warm timer first so only hoverCloseTimer is pending).
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS)
      expect(vi.getTimerCount()).toBe(0)
      ctx.scrub.leave()
      expect(vi.getTimerCount()).toBe(1)
      const pressClearSpy = vi.spyOn(globalThis, 'clearTimeout')
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 198 }))
      expect(pressClearSpy).toHaveBeenCalledTimes(1)
      pressClearSpy.mockRestore()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS * 2)
      expect(ctx.scrub.state()?.phase).toBe('press')
      ctx.scrub.cancel()

      // cancel() clears a pending close timer so no timer remains scheduled.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS)
      expect(vi.getTimerCount()).toBe(0)
      ctx.scrub.leave()
      expect(vi.getTimerCount()).toBe(1)
      const cancelClearSpy = vi.spyOn(globalThis, 'clearTimeout')
      ctx.scrub.cancel()
      expect(cancelClearSpy).toHaveBeenCalledTimes(1)
      cancelClearSpy.mockRestore()
      expect(vi.getTimerCount()).toBe(0)
      expect(ctx.scrub.state()).toBeNull()
      ctx.dispose()
    })

    it('commits landmark and position targets from hover via selectTarget and ignores invalid states or origin', () => {
      const entry10 = makeEntry(10n, 'prompt')
      const entry50 = makeEntry(50n, 'turn-waiting')
      const entry90 = makeEntry(90n, 'prompt')
      const range = { minSeq: 1n, maxSeq: 100n }
      const ctx = setup({
        entries: [entry10, entry50, entry90],
        range,
      })

      // No-op when state is null.
      ctx.scrub.selectTarget({ kind: 'landmark', entry: entry90 })
      expect(ctx.commit).not.toHaveBeenCalled()

      // Hover and select a landmark.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      ctx.scrub.selectTarget({ kind: 'origin' })
      expect(ctx.commit).not.toHaveBeenCalled()
      expect(ctx.scrub.state()?.phase).toBe('hover')

      ctx.scrub.selectTarget({ kind: 'landmark', entry: entry90 })
      expect(ctx.scrub.state()).toBeNull()
      expect(ctx.onSeekInterrupt).toHaveBeenCalledTimes(1)
      expect(ctx.scrub.heldPart()).toBe('caret')
      expect(ctx.hold.fraction()).toBeCloseTo(seqFraction(90n, range)!, 6)
      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit).toHaveBeenCalledWith(90n, ctx.scrollOrigin)

      // Separate hover selecting a position target.
      ctx.onSeekInterrupt.mockClear()
      ctx.commit.mockClear()
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      ctx.scrub.selectTarget({ kind: 'position', seq: 42n })
      expect(ctx.scrub.state()).toBeNull()
      expect(ctx.onSeekInterrupt).toHaveBeenCalledTimes(1)
      expect(ctx.scrub.heldPart()).toBe('caret')
      expect(ctx.hold.fraction()).toBeCloseTo(seqFraction(42n, range)!, 6)
      expect(ctx.commit).toHaveBeenCalledTimes(1)
      expect(ctx.commit).toHaveBeenCalledWith(42n, ctx.scrollOrigin)

      // No-op during press phase.
      ctx.commit.mockClear()
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 198 }))
      ctx.scrub.selectTarget({ kind: 'landmark', entry: entry10 })
      expect(ctx.commit).not.toHaveBeenCalled()
      expect(ctx.scrub.state()?.phase).toBe('press')
      ctx.dispose()
    })

    it('accumulates wheel deltas, caps at one step, resets on reversal, and keeps lensFraction anchored in hover', () => {
      const entries = [10n, 30n, 50n, 70n, 90n].map(seq => makeEntry(seq, 'prompt'))
      const range = { minSeq: 1n, maxSeq: 100n }
      const ctx = setup({ entries, range })

      // Returns false when state is null.
      expect(ctx.scrub.stepWheel(100)).toBe(false)

      const y10 = railYOfSeq(10n, range, ctx.railHeightPx, ctx.thumbHeightPx)!
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: y10 }))
      flushRaf()
      const initial = ctx.scrub.state()!
      expect(initial.target).toEqual({ kind: 'landmark', entry: entries[0] })
      const initialLensFraction = initial.lensFraction

      // Edge deltas consume event without stepping.
      expect(ctx.scrub.stepWheel(0)).toBe(true)
      expect(ctx.scrub.stepWheel(Number.NaN)).toBe(true)
      expect(ctx.scrub.stepWheel(Number.POSITIVE_INFINITY)).toBe(true)
      expect(ctx.scrub.state()!.target).toEqual({ kind: 'landmark', entry: entries[0] })

      // Sub-threshold accumulation stays below LENS_WHEEL_STEP_PX, then crossing it steps to 30n.
      const subStep = LENS_WHEEL_STEP_PX - 1
      const part = Math.floor(subStep / 2)
      expect(ctx.scrub.stepWheel(part)).toBe(true)
      expect(ctx.scrub.stepWheel(subStep - part)).toBe(true)
      expect(ctx.scrub.state()!.target).toEqual({ kind: 'landmark', entry: entries[0] })

      expect(ctx.scrub.stepWheel(1)).toBe(true)
      const afterFirstStep = ctx.scrub.state()!
      expect(afterFirstStep.target).toEqual({ kind: 'landmark', entry: entries[1] })
      expect(afterFirstStep.fraction).toBeCloseTo(seqFraction(30n, range)!, 6)
      expect(afterFirstStep.lensFraction).toBe(initialLensFraction)

      // Large single delta caps at one landmark (30n -> 50n, not 90n).
      expect(ctx.scrub.stepWheel(LENS_WHEEL_STEP_PX * 3)).toBe(true)
      expect(ctx.scrub.state()!.target).toEqual({ kind: 'landmark', entry: entries[2] })
      expect(ctx.scrub.state()!.lensFraction).toBe(initialLensFraction)

      // Sub-threshold positive delta followed by negative reversal resets accumulator.
      expect(ctx.scrub.stepWheel(subStep)).toBe(true)
      expect(ctx.scrub.state()!.target).toEqual({ kind: 'landmark', entry: entries[2] })
      expect(ctx.scrub.stepWheel(-part)).toBe(true)
      expect(ctx.scrub.state()!.target).toEqual({ kind: 'landmark', entry: entries[2] })
      expect(ctx.scrub.stepWheel(-(LENS_WHEEL_STEP_PX - part))).toBe(true)
      expect(ctx.scrub.state()!.target).toEqual({ kind: 'landmark', entry: entries[1] })
      expect(ctx.scrub.state()!.lensFraction).toBe(initialLensFraction)

      // Empty valid entries returns true without throwing.
      ctx.setEntries([])
      expect(ctx.scrub.stepWheel(100)).toBe(true)
      ctx.dispose()
    })

    it('skips state updates, layout reads, and warmLabels rescheduling when wheel-stepping clamps at a boundary', () => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      const entries = [10n, 90n].map(seq => makeEntry(seq, 'prompt'))
      const range = { minSeq: 1n, maxSeq: 100n }
      const ctx = setup({ entries, range })
      const y10 = railYOfSeq(10n, range, ctx.railHeightPx, ctx.thumbHeightPx)!

      // Hover on first landmark, flush warmLabels, then wheel upward past the boundary.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: y10 }))
      flushRaf()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(1)
      const hoverStateBefore = ctx.scrub.state()
      const rectSpy = vi.spyOn(ctx.el, 'getBoundingClientRect')
      rectSpy.mockClear()

      expect(ctx.scrub.stepWheel(-100)).toBe(true)
      expect(ctx.scrub.state()).toBe(hoverStateBefore)
      expect(rectSpy).not.toHaveBeenCalled()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS * 2)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(1)

      // During a stationary track press, raw wheel events and clamped steps also avoid getBoundingClientRect() and redundant state updates.
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(2)
      const pressStateBefore = ctx.scrub.state()
      rectSpy.mockClear()

      window.dispatchEvent(new WheelEvent('wheel', { deltaY: -10, cancelable: true }))
      window.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, cancelable: true }))
      expect(rectSpy).not.toHaveBeenCalled()
      expect(ctx.scrub.state()).toBe(pressStateBefore)
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS * 2)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(2)
      ctx.dispose()
    })

    it('reads scrollState before calling onSeekInterrupt in selectTarget', () => {
      const entry10 = makeEntry(10n, 'prompt')
      const entry90 = makeEntry(90n, 'prompt')
      let currentOrigin: SavedViewportScroll = {
        anchor: { id: 'm0', offsetWithinRow: 0, seq: 80n },
        atBottom: false,
        hasMoreNewer: true,
      }
      const mutatedOrigin: SavedViewportScroll = {
        anchor: { id: 'm1', offsetWithinRow: 0, seq: 1n },
        atBottom: false,
        hasMoreNewer: true,
      }
      const el = document.createElement('div')
      el.getBoundingClientRect = vi.fn(() => ({
        left: 200,
        top: 0,
        right: 220,
        bottom: 400,
        width: 20,
        height: 400,
        x: 200,
        y: 0,
        toJSON: () => ({}),
      }) as DOMRect)
      const commit = vi.fn(async () => true)
      let dispose!: () => void
      let scrub!: ReturnType<typeof createRailScrub>
      createRoot((d) => {
        dispose = d
        scrub = createRailScrub({
          el: () => el,
          entries: () => [entry10, entry90],
          range: () => ({ minSeq: 1n, maxSeq: 100n }),
          railHeightPx: () => 400,
          thumbHeightPx: () => 24,
          thumbPx: () => ({ topPx: 300, heightPx: 24 }),
          prepared: () => prepOf([1n, 2n]),
          windowFirstSeq: () => 1n,
          windowLastSeq: () => 2n,
          scrollState: () => currentOrigin,
          previewScrollTo: vi.fn(),
          onSeekInterrupt: () => {
            currentOrigin = mutatedOrigin
          },
          commit,
          restoreOrigin: vi.fn(),
          hold: createDragReleaseHold(),
          warmLabels: vi.fn(),
        })
      })
      try {
        scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
        flushRaf()
        scrub.selectTarget({ kind: 'landmark', entry: entry90 })
        expect(commit).toHaveBeenCalledWith(90n, {
          anchor: { id: 'm0', offsetWithinRow: 0, seq: 80n },
          atBottom: false,
          hasMoreNewer: true,
        })
      }
      finally {
        dispose()
      }
    })

    it('cancels hover warmLabels immediately on leave, re-arms it on enter before firing, and does not re-fire once flushed', () => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      const ctx = setup()

      // Brushing across the rail and leaving must not trigger warmLabels at 120 ms before the 180 ms close timer.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      ctx.scrub.leave()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS)
      expect(ctx.warmLabels).not.toHaveBeenCalled()
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS)
      expect(ctx.scrub.state()).toBeNull()

      // Crossing into the lens before close re-arms warmLabels.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      ctx.scrub.leave()
      vi.advanceTimersByTime(50)
      ctx.scrub.enter()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(1)

      // Leaving and re-entering after warmLabels already flushed must not fire it a second time.
      ctx.scrub.leave()
      vi.advanceTimersByTime(50)
      ctx.scrub.enter()
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS * 2)
      expect(ctx.warmLabels).toHaveBeenCalledTimes(1)
      ctx.dispose()
    })

    it('aborts a queued hover rAF on stepWheel and on enter while a hover lens is open', () => {
      const entries = [10n, 30n, 50n, 70n, 90n].map(seq => makeEntry(seq, 'prompt'))
      const range = { minSeq: 1n, maxSeq: 100n }
      const ctx = setup({ entries, range })
      const y10 = railYOfSeq(10n, range, ctx.railHeightPx, ctx.thumbHeightPx)!
      const y90 = railYOfSeq(90n, range, ctx.railHeightPx, ctx.thumbHeightPx)!

      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: y10 }))
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[0] })

      // Queued rail hover move before stepWheel must not overwrite the stepped target.
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: y90 }))
      expect(ctx.scrub.stepWheel(100)).toBe(true)
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual({ kind: 'landmark', entry: entries[1] })

      // Queued rail hover move before entering the open lens must not shift lensFraction or target.
      const beforeEnter = ctx.scrub.state()!
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: y90 }))
      ctx.scrub.enter()
      flushRaf()
      expect(ctx.scrub.state()?.target).toEqual(beforeEnter.target)
      expect(ctx.scrub.state()?.lensFraction).toBe(beforeEnter.lensFraction)
      ctx.dispose()
    })
  })

  describe('press edge regressions', () => {
    it('syncs unflushed horizontal level-1 drag before stepPress, preserves stepped target across horizontal level crossings and 1 px release tremor', () => {
      const e10 = makeEntry(10n, 'prompt')
      const e20 = makeEntry(20n, 'failed-row') // ambient (level 1 only)
      const e30 = makeEntry(30n, 'prompt')
      const e50 = makeEntry(50n, 'prompt')
      const range = { minSeq: 1n, maxSeq: 100n }
      const y10 = railYOfSeq(10n, range, 400, 24)!
      const y50 = railYOfSeq(50n, range, 400, 24)!

      // 1. Unflushed off-rail horizontal move into level 1 followed immediately by wheel step must step onto ambient 20n.
      const ctx1 = setup({
        entries: [e10, e20, e30, e50],
        range,
        rectLeft: 200,
      })
      ctx1.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      ctx1.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 }))
      expect(ctx1.scrub.stepWheel(100)).toBe(true)
      expect(ctx1.scrub.state()?.level).toBe(1)
      expect(ctx1.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e20 })
      ctx1.dispose()

      // 2. Purely horizontal slide from level 0 to level 1 after stepping onto 50n (overlapping scrubOrigin.px) keeps 50n, and 1 px release tremor still commits 50n.
      const ctx2 = setup({
        entries: [e10, e30, e50],
        range,
        thumbPx: { topPx: y50 - 12, heightPx: 24 },
        rectLeft: 200,
      })
      ctx2.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      expect(ctx2.scrub.stepWheel(100)).toBe(true)
      expect(ctx2.scrub.stepWheel(100)).toBe(true)
      expect(ctx2.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e50 })

      ctx2.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 }))
      flushRaf()
      expect(ctx2.scrub.state()?.level).toBe(1)
      expect(ctx2.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e50 })

      // 1 px release tremor still commits stepped entry 50n rather than cancelling to origin.
      ctx2.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 120, clientY: y10 + 1 }))
      expect(ctx2.commit).toHaveBeenCalledTimes(1)
      expect(ctx2.commit).toHaveBeenCalledWith(50n, ctx2.scrollOrigin)
      ctx2.dispose()
    })

    it('drops ambient stepped targets on level 1 to 0 exit, preserves non-ambient targets, and enforces the 3 px vertical exit deadband', () => {
      const e10 = makeEntry(10n, 'prompt')
      const e20 = makeEntry(20n, 'failed-row') // ambient (level 1 only)
      const e30 = makeEntry(30n, 'prompt')
      const e50 = makeEntry(50n, 'prompt')
      const range = { minSeq: 1n, maxSeq: 100n }
      const y10 = railYOfSeq(10n, range, 400, 24)!
      const y50 = railYOfSeq(50n, range, 400, 24)!

      // 1. Sliding back from level 1 to level 0 while stepped on an ambient entry clears the ambient target.
      const ctxAmbient = setup({
        entries: [e10, e20, e50],
        range,
        rectLeft: 200,
      })
      ctxAmbient.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      ctxAmbient.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 }))
      flushRaf()
      expect(ctxAmbient.scrub.stepWheel(100)).toBe(true)
      expect(ctxAmbient.scrub.state()?.level).toBe(1)
      expect(ctxAmbient.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e20 })

      ctxAmbient.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: y10 }))
      flushRaf()
      expect(ctxAmbient.scrub.state()?.level).toBe(0)
      expect(ctxAmbient.scrub.state()?.target).toEqual({ kind: 'position', seq: 20n })
      expect(ctxAmbient.scrub.state()?.rows.some(r => r.target.kind === 'landmark' && r.target.entry.seq === 20n)).toBe(false)
      ctxAmbient.dispose()

      // 2. Sliding back from level 1 to level 0 while stepped on a non-ambient entry preserves it and filters ambient rows.
      const ctxPrompt = setup({
        entries: [e10, e20, e30, e50],
        range,
        rectLeft: 200,
      })
      ctxPrompt.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      ctxPrompt.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: y10 }))
      flushRaf()
      expect(ctxPrompt.scrub.stepWheel(100)).toBe(true)
      expect(ctxPrompt.scrub.stepWheel(100)).toBe(true)
      expect(ctxPrompt.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e30 })

      ctxPrompt.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: y10 }))
      flushRaf()
      expect(ctxPrompt.scrub.state()?.level).toBe(0)
      expect(ctxPrompt.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e30 })
      expect(ctxPrompt.scrub.state()?.rows.some(r => r.target.kind === 'landmark' && r.target.entry.seq === 20n)).toBe(false)
      ctxPrompt.dispose()

      // 3. Vertical drag deadband: < 3 px keeps the stepped entry on move and release; >= 3 px exits stepped mode.
      const ctxMoveDeadband = setup({
        entries: [e10, e50],
        range,
        thumbPx: { topPx: y50 - 12, heightPx: 24 },
        rectLeft: 200,
      })
      ctxMoveDeadband.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      expect(ctxMoveDeadband.scrub.stepWheel(100)).toBe(true)
      expect(ctxMoveDeadband.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e50 })

      ctxMoveDeadband.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: y10 + 2 }))
      flushRaf()
      expect(ctxMoveDeadband.scrub.state()?.target).toEqual({ kind: 'landmark', entry: e50 })

      ctxMoveDeadband.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 205, clientY: y10 + 3 }))
      flushRaf()
      expect(ctxMoveDeadband.scrub.state()?.target).toEqual({ kind: 'origin' })
      ctxMoveDeadband.dispose()

      // Release at +2 px commits stepped entry 50n; release at +3 px falls through to pixel resolution (origin -> no commit).
      const ctxReleaseKeep = setup({
        entries: [e10, e50],
        range,
        thumbPx: { topPx: y50 - 12, heightPx: 24 },
        rectLeft: 200,
      })
      ctxReleaseKeep.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      expect(ctxReleaseKeep.scrub.stepWheel(100)).toBe(true)
      ctxReleaseKeep.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: y10 + 2 }))
      expect(ctxReleaseKeep.commit).toHaveBeenCalledTimes(1)
      expect(ctxReleaseKeep.commit).toHaveBeenCalledWith(50n, ctxReleaseKeep.scrollOrigin)
      ctxReleaseKeep.dispose()

      const ctxReleaseExit = setup({
        entries: [e10, e50],
        range,
        thumbPx: { topPx: y50 - 12, heightPx: 24 },
        rectLeft: 200,
      })
      ctxReleaseExit.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: y10 }))
      expect(ctxReleaseExit.scrub.stepWheel(100)).toBe(true)
      ctxReleaseExit.el.dispatchEvent(makePointerEvent('pointerup', { clientX: 205, clientY: y10 + 3 }))
      expect(ctxReleaseExit.commit).not.toHaveBeenCalled()
      ctxReleaseExit.dispose()
    })

    it('re-anchors level-1 drag when entry density changes mid-drag and steps page-mode wheel when rail height is zero', () => {
      const entries600 = Array.from({ length: 600 }, (_, i) => makeEntry(BigInt(i + 1), 'prompt'))
      const entries1200 = Array.from({ length: 1200 }, (_, i) => makeEntry(BigInt(i + 1), 'prompt'))
      const ctx = setup({
        entries: entries600,
        range: { minSeq: 1n, maxSeq: 600n },
        railHeightPx: 624,
        thumbHeightPx: 24,
        thumbPx: { topPx: 0, heightPx: 24 },
        rectLeft: 200,
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 300 }))
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 300 }))
      flushRaf()
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 332 }))
      flushRaf()
      const caretBefore = centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)
      expect(caretBefore).toBeCloseTo(302, 3)

      // Streaming doubles landmark density mid-drag; caret must not jump backward.
      ctx.setEntries(entries1200)
      ctx.setRange({ minSeq: 1n, maxSeq: 1200n })
      ctx.el.dispatchEvent(makePointerEvent('pointermove', { clientX: 136, clientY: 332 }))
      flushRaf()
      const caretAfter = centerAxisY(ctx.scrub.state()!.fraction, ctx.railHeightPx, ctx.thumbHeightPx)
      expect(caretAfter).toBeCloseTo(302, 3)
      ctx.dispose()

      // Page-mode wheel event steps on first notch even when railHeight is 0.
      const zeroCtx = setup({
        entries: [
          makeEntry(10n, 'prompt'),
          makeEntry(50n, 'prompt'),
        ],
        railHeightPx: 0,
        thumbHeightPx: 24,
        thumbPx: null,
      })
      zeroCtx.el.getBoundingClientRect = vi.fn(() => ({
        left: 200,
        top: 0,
        right: 220,
        bottom: 0,
        width: 20,
        height: 0,
        x: 200,
        y: 0,
        toJSON: () => ({}),
      }) as DOMRect)
      zeroCtx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 0 }))
      expect(zeroCtx.scrub.state()?.target).toEqual({
        kind: 'landmark',
        entry: makeEntry(10n, 'prompt'),
      })
      window.dispatchEvent(new WheelEvent('wheel', { deltaY: 1, deltaMode: 2, cancelable: true }))
      expect(zeroCtx.scrub.state()?.target).toEqual({
        kind: 'landmark',
        entry: makeEntry(50n, 'prompt'),
      })
      zeroCtx.dispose()
    })

    it('cancels pending hover warmLabels when setPointerCapture throws and cleans up listeners if buildSnapshot throws', () => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      const ctx = setup()
      ctx.scrub.hover(makePointerEvent('pointermove', { clientX: 205, clientY: 198 }))
      flushRaf()
      ctx.el.setPointerCapture = vi.fn(() => {
        throw new Error('capture failed')
      })
      ctx.scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 198 }))
      vi.advanceTimersByTime(LENS_WARM_DEBOUNCE_MS * 2)
      expect(ctx.warmLabels).not.toHaveBeenCalled()
      ctx.dispose()

      // If deps.entries() throws during press snapshot, window wheel listener must not leak.
      const el = document.createElement('div')
      el.setPointerCapture = vi.fn()
      el.releasePointerCapture = vi.fn()
      el.getBoundingClientRect = vi.fn(() => ({
        left: 200,
        top: 0,
        right: 220,
        bottom: 400,
        width: 20,
        height: 400,
        x: 200,
        y: 0,
        toJSON: () => ({}),
      }) as DOMRect)
      let dispose!: () => void
      let hold!: ReturnType<typeof createDragReleaseHold>
      let scrub!: ReturnType<typeof createRailScrub>
      createRoot((d) => {
        dispose = d
        hold = createDragReleaseHold()
        scrub = createRailScrub({
          el: () => el,
          entries: () => {
            throw new Error('entries failed')
          },
          range: () => ({ minSeq: 1n, maxSeq: 100n }),
          railHeightPx: () => 400,
          thumbHeightPx: () => 24,
          thumbPx: () => null,
          prepared: () => prepOf([1n, 2n]),
          windowFirstSeq: () => 1n,
          windowLastSeq: () => 2n,
          scrollState: () => undefined,
          previewScrollTo: vi.fn(),
          onSeekInterrupt: vi.fn(),
          commit: vi.fn(async () => true),
          restoreOrigin: vi.fn(),
          hold,
          warmLabels: vi.fn(),
        })
      })
      try {
        expect(() => scrub.press(makePointerEvent('pointerdown', { clientX: 205, clientY: 100 }))).toThrow('entries failed')
        const wheel = new WheelEvent('wheel', { deltaY: 120, cancelable: true })
        window.dispatchEvent(wheel)
        expect(wheel.defaultPrevented).toBe(false)
        expect(hold.begin()).toBe(true)
        hold.end()
      }
      finally {
        dispose()
      }
    })
  })
})
