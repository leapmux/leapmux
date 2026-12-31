import type { PreparedGeometry, RailRange } from './chatScrollRailGeometry'
import type { RailScrollMetrics } from './chatScrollRailMetrics'
import type { TimelineEntry } from './timeline/landmark'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { cleanup, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { settle } from '~/test-support/async'
import { createManualFrames } from '~/test-support/manualFrames'
import { pointerEvent } from '~/test-support/pointer'
import { ChatScrollRail } from './ChatScrollRail'
import * as styles from './ChatScrollRail.css'
import { makeTimelineEntry, prepOf } from './chatScrollRail.testkit'
import * as railLayout from './timeline/railLayout'
import { railYOfSeq } from './timeline/railLayout'
import * as lensStyles from './timeline/RailLens.css'
import { LENS_HOVER_CLOSE_DELAY_MS } from './timeline/railScrub'

const RAIL_H = 400
const RAIL_LEFT = 300
const RAIL_TOP = 0

let frames!: ReturnType<typeof createManualFrames>
let lastResizeObserver: MockResizeObserver | undefined

class MockResizeObserver {
  private cb: ResizeObserverCallback
  constructor(cb: ResizeObserverCallback) {
    this.cb = cb
    // oxlint-disable-next-line typescript/no-this-alias
    lastResizeObserver = this
  }

  observe = vi.fn((el: Element) => {
    this.cb([
      { target: el } as ResizeObserverEntry,
    ], this as unknown as ResizeObserver)
  })

  unobserve = vi.fn()
  disconnect = vi.fn()
}

beforeEach(() => {
  frames = createManualFrames()
  vi.stubGlobal('ResizeObserver', MockResizeObserver)
  vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
  vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function flushRaf() {
  frames.runFrames()
}

function makeEntry(seq: bigint, role: TimelineEntry['role'], atMs = 1_700_000_000_000): TimelineEntry {
  return makeTimelineEntry(seq, role, atMs)
}

function makePointerEvent(
  type: string,
  opts: { clientX?: number, clientY?: number, button?: number, pointerType?: string, pointerId?: number, bubbles?: boolean } = {},
): PointerEvent {
  return pointerEvent(type, {
    x: opts.clientX ?? RAIL_LEFT + 5,
    y: opts.clientY ?? 0,
    button: opts.button ?? 0,
    pointerType: opts.pointerType ?? 'mouse',
    pointerId: opts.pointerId ?? 1,
    ...(opts.bubbles !== undefined
      ? { bubbles: opts.bubbles }
      : {}),
  })
}

function configureRailElement(rail: HTMLElement) {
  Object.defineProperty(rail, 'clientHeight', { value: RAIL_H, configurable: true })
  rail.getBoundingClientRect = vi.fn(() => ({
    left: RAIL_LEFT,
    top: RAIL_TOP,
    right: RAIL_LEFT + 20,
    bottom: RAIL_TOP + RAIL_H,
    width: 20,
    height: RAIL_H,
    x: RAIL_LEFT,
    y: RAIL_TOP,
    toJSON: () => ({}),
  }) as DOMRect)
  rail.setPointerCapture = vi.fn()
  rail.releasePointerCapture = vi.fn()
}

function renderRail(opts: {
  entries?: TimelineEntry[]
  range?: RailRange
  returnPointSeq?: bigint
  hidden?: boolean
  scrollActive?: boolean
  windowSeqs?: bigint[]
  metrics?: RailScrollMetrics
  searchMatchSeqs?: readonly bigint[]
  activeSearchMatchSeq?: bigint
  jumpToImpl?: (seq: bigint, options?: { origin?: SavedViewportScroll }) => Promise<boolean>
} = {}) {
  const scrollEl = document.createElement('div')
  Object.defineProperty(scrollEl, 'scrollHeight', { value: 2000, configurable: true })
  Object.defineProperty(scrollEl, 'clientHeight', { value: 400, configurable: true })
  scrollEl.scrollTop = 100

  const [entries, setEntries] = createSignal<readonly TimelineEntry[]>(opts.entries ?? [
    makeEntry(10n, 'prompt'),
    makeEntry(50n, 'turn-waiting'),
    makeEntry(90n, 'turn-failed'),
  ])
  const [range, setRange] = createSignal<RailRange>(opts.range ?? { minSeq: 1n, maxSeq: 100n })
  const [returnPointSeq, setReturnPointSeq] = createSignal<bigint | undefined>(opts.returnPointSeq)
  const [searchMatchSeqs, setSearchMatchSeqs] = createSignal<readonly bigint[] | undefined>(opts.searchMatchSeqs)
  const [activeSearchMatchSeq, setActiveSearchMatchSeq] = createSignal<bigint | undefined>(opts.activeSearchMatchSeq)
  const [hidden, setHidden] = createSignal(opts.hidden ?? false)
  const [scrollActive, setScrollActive] = createSignal(opts.scrollActive ?? true)
  const [prepared, setPrepared] = createSignal<PreparedGeometry>(
    prepOf(opts.windowSeqs ?? [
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
      11n,
      12n,
      13n,
      14n,
      15n,
      16n,
      17n,
      18n,
      19n,
      20n,
    ]),
  )
  const [metrics, setMetrics] = createSignal<RailScrollMetrics>(opts.metrics ?? {
    contentTop: 0,
    dist: 1600,
    clientHeight: 400,
  })

  const scrollOrigin: SavedViewportScroll = {
    anchor: { id: 'm0', offsetWithinRow: 0, seq: 1n },
    atBottom: false,
    hasMoreNewer: true,
  }
  const jumpTo = vi.fn(opts.jumpToImpl ?? (async () => true))
  const restoreOrigin = vi.fn()
  const previewScrollTo = vi.fn()
  const onActivity = vi.fn()
  const onSeekInterrupt = vi.fn()
  const warmLabels = vi.fn()

  const view = render(() => (
    <ChatScrollRail
      scrollEl={scrollEl}
      prepared={prepared}
      metrics={metrics}
      range={range()}
      entries={entries()}
      returnPointSeq={returnPointSeq()}
      nowMs={1_700_000_000_000}
      hidden={hidden()}
      scrollActive={scrollActive()}
      onActivity={onActivity}
      hasMoreOlder={false}
      hasMoreNewer={true}
      navigator={{ jumpTo, restoreOrigin }}
      scrollState={() => scrollOrigin}
      previewScrollTo={previewScrollTo}
      onSeekInterrupt={onSeekInterrupt}
      labelFor={() => undefined}
      warmLabels={warmLabels}
      searchMatchSeqs={searchMatchSeqs()}
      activeSearchMatchSeq={activeSearchMatchSeq()}
    />
  ))

  view.container.appendChild(scrollEl)

  const rail = view.queryByTestId('chat-scroll-rail')
  if (rail)
    configureRailElement(rail)

  return {
    ...view,
    scrollEl,
    scrollOrigin,
    setEntries,
    setRange,
    setReturnPointSeq,
    setSearchMatchSeqs,
    setActiveSearchMatchSeq,
    setHidden,
    setScrollActive,
    setPrepared,
    setMetrics,
    jumpTo,
    restoreOrigin,
    previewScrollTo,
    onActivity,
    onSeekInterrupt,
    warmLabels,
  }
}

// Configure clientHeight on HTMLElement prototype inside a helper for mount-time ResizeObserver.
let savedClientHeightDesc: PropertyDescriptor | undefined

function withRailHeight(fn: () => void) {
  savedClientHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', {
    configurable: true,
    get() {
      if ((this as HTMLElement).dataset?.testid === 'chat-scroll-rail')
        return RAIL_H
      return 0
    },
  })
  try {
    fn()
  }
  finally {
    if (savedClientHeightDesc)
      Object.defineProperty(HTMLElement.prototype, 'clientHeight', savedClientHeightDesc)
  }
}

describe('ChatScrollRail', () => {
  it('draws one mark per landmark in the two lanes with lane, role, and count', () => {
    withRailHeight(() => {
      const ctx = renderRail({
        entries: [
          makeEntry(10n, 'prompt'),
          makeEntry(50n, 'turn-waiting'),
          makeEntry(90n, 'turn-failed'),
        ],
      })
      const marks = ctx.getAllByTestId('chat-scroll-rail-mark')
      expect(marks).toHaveLength(3)
      expect(marks.map(m => ({
        lane: m.dataset.lane,
        role: m.dataset.role,
        count: m.dataset.count,
        seq: m.dataset.seq,
      }))).toEqual([
        {
          lane: 'reader',
          role: 'prompt',
          count: '1',
          seq: '10',
        },
        {
          lane: 'attention',
          role: 'turn-waiting',
          count: '1',
          seq: '50',
        },
        {
          lane: 'attention',
          role: 'turn-failed',
          count: '1',
          seq: '90',
        },
      ])
    })
  })

  it('merges two landmarks within one 6 px pitch into one mark with data-count="2"', () => {
    withRailHeight(() => {
      const ctx = renderRail({
        range: { minSeq: 1n, maxSeq: 1000n },
        entries: [
          makeEntry(500n, 'prompt'),
          makeEntry(501n, 'answer'),
        ],
      })
      const marks = ctx.getAllByTestId('chat-scroll-rail-mark')
      expect(marks).toHaveLength(1)
      expect(marks[0]!.dataset.count).toBe('2')
      expect(marks[0]!.dataset.role).toBe('prompt')
    })
  })

  it('draws density cells inside the painted track and marks only counted failed rows as errors', () => {
    withRailHeight(() => {
      const suppressedFailedRow: TimelineEntry = {
        ...makeEntry(40n, 'failed-row'),
        countsAsError: false,
      }
      const ctx = renderRail({
        entries: [
          makeEntry(20n, 'report'),
          suppressedFailedRow,
          makeEntry(60n, 'failed-row'),
        ],
      })
      const track = ctx.getByTestId('chat-scroll-rail-track')
      const cells = ctx.getAllByTestId('chat-scroll-rail-density')
      expect(cells).toHaveLength(3)
      for (const cell of cells)
        expect(track.contains(cell)).toBe(true)
      expect(cells[0]!.dataset.error).toBeUndefined()
      expect(cells[1]!.dataset.error).toBeUndefined()
      expect(cells[2]!.dataset.error).toBe('true')
    })
  })

  it('draws the read line at the return point, none without one, and none for an unsafe range', () => {
    withRailHeight(() => {
      const ctx = renderRail({ returnPointSeq: 50n })
      expect(ctx.getByTestId('chat-scroll-rail-read-line')).toBeTruthy()

      ctx.setReturnPointSeq(undefined)
      expect(ctx.queryByTestId('chat-scroll-rail-read-line')).toBeNull()

      ctx.setReturnPointSeq(50n)
      expect(ctx.getByTestId('chat-scroll-rail-read-line')).toBeTruthy()

      const huge = BigInt(Number.MAX_SAFE_INTEGER) + 10n
      ctx.setRange({ minSeq: huge, maxSeq: huge + 100n })
      expect(ctx.queryByTestId('chat-scroll-rail-read-line')).toBeNull()
    })
  })

  it('preserves mark DOM nodes when a new landmark changes no layout pixel', () => {
    withRailHeight(() => {
      const ctx = renderRail({
        range: { minSeq: 1n, maxSeq: 10000n },
        entries: [
          makeEntry(100n, 'prompt'),
          makeEntry(5000n, 'turn-waiting'),
        ],
      })
      const before = ctx.getAllByTestId('chat-scroll-rail-mark')
      // Grow maxSeq by 1: 100 and 5000 stay in the exact same 6px buckets.
      ctx.setRange({ minSeq: 1n, maxSeq: 10001n })
      const after = ctx.getAllByTestId('chat-scroll-rail-mark')
      expect(after).toHaveLength(before.length)
      expect(after[0]).toBe(before[0])
      expect(after[1]).toBe(before[1])
    })
  })

  it('shows caret and lens on hover, leaves thumb in place, and calls no jump', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      const thumbBefore = ctx.getByTestId('chat-scroll-rail-thumb').style.top

      rail.dispatchEvent(makePointerEvent('pointermove', { clientY: 200 }))
      flushRaf()
      expect(ctx.getByTestId('chat-scroll-rail-caret')).toBeTruthy()
      expect(ctx.getByTestId('chat-rail-lens')).toBeTruthy()
      expect(ctx.getByTestId('chat-scroll-rail-thumb').style.top).toBe(thumbBefore)
      expect(ctx.jumpTo).not.toHaveBeenCalled()
    })
  })

  it('commits the landmark seq with press origin on press and release over a mark', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      // seq 50 in [1..100] -> y = 198.12
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 198 }))
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 198 }))

      expect(ctx.jumpTo).toHaveBeenCalledTimes(1)
      expect(ctx.jumpTo).toHaveBeenCalledWith(50n, { origin: ctx.scrollOrigin })
    })
  })

  it('commits the position seq on press and release over empty track', () => {
    withRailHeight(() => {
      const ctx = renderRail({
        entries: [
          makeEntry(1n, 'prompt'),
        ],
      })
      const rail = ctx.getByTestId('chat-scroll-rail')
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))

      expect(ctx.jumpTo).toHaveBeenCalledTimes(1)
      expect(ctx.jumpTo).toHaveBeenCalledWith(51n, { origin: ctx.scrollOrigin })
    })
  })

  it('leaves the thumb in place while the caret moves during a track scrub', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      const thumbBefore = ctx.getByTestId('chat-scroll-rail-thumb').style.top

      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 150 }))
      rail.dispatchEvent(makePointerEvent('pointermove', { clientY: 260 }))
      flushRaf()

      expect(ctx.getByTestId('chat-scroll-rail-thumb').style.top).toBe(thumbBefore)
      expect(Number.parseFloat(ctx.getByTestId('chat-scroll-rail-caret').style.top)).toBeCloseTo(260, 1)
    })
  })

  it('commits nothing when a track press returns to the thumb and releases', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      // Thumb sits at topPx=0, height=24 -> centre is 12.
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
      rail.dispatchEvent(makePointerEvent('pointermove', { clientY: 12 }))
      flushRaf()
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 12 }))

      expect(ctx.jumpTo).not.toHaveBeenCalled()
    })
  })

  it('moves the thumb with no caret, live-scrolls in window, and jumps at release on thumb drag', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      // Thumb is at topPx=0, height=24. Press at y=12 (centre of thumb).
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 12 }))
      expect(ctx.queryByTestId('chat-scroll-rail-caret')).toBeNull()

      // Drag to y=40 (inside window seqs 1..20).
      rail.dispatchEvent(makePointerEvent('pointermove', { clientY: 40 }))
      flushRaf()
      expect(ctx.queryByTestId('chat-scroll-rail-caret')).toBeNull()
      expect(Number.parseFloat(ctx.getByTestId('chat-scroll-rail-thumb').style.top)).toBeCloseTo(28, 1)
      expect(ctx.previewScrollTo).toHaveBeenCalled()

      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 40 }))
      expect(ctx.jumpTo).toHaveBeenCalledTimes(1)
      expect(ctx.jumpTo.mock.calls[0]![1]).toEqual({ origin: ctx.scrollOrigin })
    })
  })

  it('calls no jump on a thumb press and release with no move', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 12 }))
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 12 }))
      expect(ctx.jumpTo).not.toHaveBeenCalled()
    })
  })

  it('returns the thumb to the view position with no caret when tapping the held thumb of an unsettled drag', () => {
    withRailHeight(() => {
      const never = new Promise<boolean>(() => {})
      const ctx = renderRail({
        jumpToImpl: () => never,
      })
      const rail = ctx.getByTestId('chat-scroll-rail')
      const viewThumbTop = ctx.getByTestId('chat-scroll-rail-thumb').style.top

      // Drag thumb from y=12 to y=200 and release -> thumb stays held at y=200 (topPx=188).
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 12 }))
      rail.dispatchEvent(makePointerEvent('pointermove', { clientY: 200 }))
      flushRaf()
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
      expect(Number.parseFloat(ctx.getByTestId('chat-scroll-rail-thumb').style.top)).toBeCloseTo(188, 1)

      // Tap the held thumb at y=200 with no move -> returns to view thumb, no caret.
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
      expect(ctx.getByTestId('chat-scroll-rail-thumb').style.top).toBe(viewThumbTop)
      expect(ctx.queryByTestId('chat-scroll-rail-caret')).toBeNull()
    })
  })

  it('holds the caret after a track release and the thumb after a thumb release until the jump settles', async () => {
    let resolveTrack!: (v: boolean) => void
    let resolveThumb!: (v: boolean) => void
    let call = 0

    let ctx!: ReturnType<typeof renderRail>
    withRailHeight(() => {
      ctx = renderRail({
        jumpToImpl: () => {
          call++
          return new Promise<boolean>((resolve) => {
            if (call === 1)
              resolveTrack = resolve
            else
              resolveThumb = resolve
          })
        },
      })
      const rail = ctx.getByTestId('chat-scroll-rail')

      // Track scrub release holds caret.
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
      expect(ctx.getByTestId('chat-scroll-rail-caret')).toBeTruthy()
    })

    resolveTrack(true)
    await settle()
    flushRaf()
    expect(ctx.queryByTestId('chat-scroll-rail-caret')).toBeNull()

    // Thumb scrub release holds thumb at release position.
    const rail = ctx.getByTestId('chat-scroll-rail')
    const viewThumbTop = ctx.getByTestId('chat-scroll-rail-thumb').style.top
    rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 12 }))
    rail.dispatchEvent(makePointerEvent('pointermove', { clientY: 200 }))
    flushRaf()
    rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
    expect(Number.parseFloat(ctx.getByTestId('chat-scroll-rail-thumb').style.top)).toBeCloseTo(188, 1)

    resolveThumb(true)
    await settle()
    flushRaf()
    expect(ctx.getByTestId('chat-scroll-rail-thumb').style.top).toBe(viewThumbTop)
  })

  it('handles railIdle without remounting, parked hover, faded press, and secondary button', () => {
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: true })
      const rail = ctx.getByTestId('chat-scroll-rail')
      expect(rail.classList.contains(styles.railIdle)).toBe(false)

      // Idle class toggles without remounting the element.
      ctx.setScrollActive(false)
      expect(ctx.getByTestId('chat-scroll-rail')).toBe(rail)
      expect(rail.classList.contains(styles.railIdle)).toBe(true)

      // Press on a faded rail lights it via onActivity and starts no scrub.
      const fadedPress = makePointerEvent('pointerdown', { clientY: 200 })
      rail.dispatchEvent(fadedPress)
      expect(ctx.onActivity).toHaveBeenCalled()
      expect(fadedPress.defaultPrevented).toBe(false)
      expect(ctx.queryByTestId('chat-rail-lens')).toBeNull()

      // Secondary button starts nothing.
      ctx.setScrollActive(true)
      const rightClick = makePointerEvent('pointerdown', { clientY: 200, button: 2 })
      rail.dispatchEvent(rightClick)
      expect(ctx.queryByTestId('chat-rail-lens')).toBeNull()
      expect(ctx.jumpTo).not.toHaveBeenCalled()

      // Parked mouse holds the rail lit even when scrollActive turns false.
      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      ctx.setScrollActive(false)
      expect(rail.classList.contains(styles.railIdle)).toBe(false)
      rail.dispatchEvent(makePointerEvent('pointerleave', { pointerType: 'mouse' }))
      expect(rail.classList.contains(styles.railIdle)).toBe(true)
    })
  })

  it('forwards wheel events over the rail to the scroll container', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      const before = ctx.scrollEl.scrollTop
      const wheel = new WheelEvent('wheel', { deltaY: 120, cancelable: true })
      rail.dispatchEvent(wheel)
      expect(ctx.scrollEl.scrollTop).toBe(before + 120)
      expect(wheel.defaultPrevented).toBe(true)
    })
  })

  it('jumps directly when clicking a hover lens row without starting a track press', async () => {
    let ctx!: ReturnType<typeof renderRail>
    let rail!: HTMLElement
    withRailHeight(() => {
      ctx = renderRail({ scrollActive: false })
      rail = ctx.getByTestId('chat-scroll-rail')
      const y10 = railYOfSeq(10n, { minSeq: 1n, maxSeq: 100n }, RAIL_H, 24)!

      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: y10 }))
      flushRaf()

      // RailLens mounts as a sibling of chat-scroll-rail so crossing onto the lens leaves the rail surface.
      const lensCard = ctx.getByTestId('chat-rail-lens')
      expect(rail.contains(lensCard)).toBe(false)
      rail.dispatchEvent(makePointerEvent('pointerleave', { pointerType: 'mouse' }))
      lensCard.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))

      const rows = ctx.getAllByTestId('chat-rail-lens-row')
      const targetRow = rows.find(r => r.dataset.seq === '90')!
      expect(targetRow.dataset.current).toBeUndefined()

      targetRow.dispatchEvent(makePointerEvent('pointerdown', { pointerType: 'mouse', clientY: y10 }))
      expect(rail.setPointerCapture).not.toHaveBeenCalled()
      expect(lensCard.classList.contains(lensStyles.lensCardInteractive)).toBe(true)
      expect(ctx.getByTestId('chat-rail-lens-hint').textContent).toBe('Drag away from the rail for fine steps')

      targetRow.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      expect(ctx.jumpTo).toHaveBeenCalledTimes(1)
      expect(ctx.jumpTo).toHaveBeenCalledWith(90n, { origin: ctx.scrollOrigin })
      expect(ctx.queryByTestId('chat-rail-lens')).toBeNull()
      expect(rail.setPointerCapture).not.toHaveBeenCalled()
      // Caret hold keeps the rail lit while the jump promise is still settling.
      expect(rail.classList.contains(styles.railIdle)).toBe(false)
    })

    // Once the jump settles and one frame clears the hold, railIdle returns cleanly with no stale hovered state.
    await settle()
    flushRaf()
    expect(rail.classList.contains(styles.railIdle)).toBe(true)
  })

  it('steps via wheel in the hover lens and off-rail track press, scrolls on bare rail hover, and suppresses wheel during thumb press', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      const y10 = railYOfSeq(10n, { minSeq: 1n, maxSeq: 100n }, RAIL_H, 24)!

      // 1. Hover rail and wheel inside the lens card: advances row and caret, keeps lensLane anchored, does not scroll chat.
      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: y10 }))
      flushRaf()

      const lensCard = ctx.getByTestId('chat-rail-lens')
      const lensLane = lensCard.parentElement as HTMLElement
      const laneTopBefore = lensLane.style.top
      const laneHeightBefore = lensLane.style.height
      const caretTopBefore = Number.parseFloat(ctx.getByTestId('chat-scroll-rail-caret').style.top)
      const scrollTopBefore = ctx.scrollEl.scrollTop

      const currentSeq = () =>
        ctx.getAllByTestId('chat-rail-lens-row').find(r => r.dataset.current === 'true')?.dataset.seq

      expect(currentSeq()).toBe('10')

      const lensWheel = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true })
      lensCard.dispatchEvent(lensWheel)
      expect(lensWheel.defaultPrevented).toBe(true)
      expect(currentSeq()).toBe('50')
      expect(Number.parseFloat(ctx.getByTestId('chat-scroll-rail-caret').style.top)).toBeGreaterThan(caretTopBefore)
      expect(lensLane.style.top).toBe(laneTopBefore)
      expect(lensLane.style.height).toBe(laneHeightBefore)
      expect(ctx.scrollEl.scrollTop).toBe(scrollTopBefore)

      // 2. Bare wheel on the rail during hover still scrolls scrollEl.
      const railWheel = new WheelEvent('wheel', { deltaY: 80, bubbles: true, cancelable: true })
      rail.dispatchEvent(railWheel)
      expect(ctx.scrollEl.scrollTop).toBe(scrollTopBefore + 80)

      // 3. Track press dragged off-rail + wheel on scrollEl advances row and caret without scrolling chat.
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientX: RAIL_LEFT + 5, clientY: y10 }))
      rail.dispatchEvent(makePointerEvent('pointermove', { clientX: RAIL_LEFT - 80, clientY: y10 }))
      flushRaf()
      expect(currentSeq()).toBe('10')
      const pressCaretBefore = Number.parseFloat(ctx.getByTestId('chat-scroll-rail-caret').style.top)
      const scrollTopBeforePressWheel = ctx.scrollEl.scrollTop

      const offRailWheel = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true })
      ctx.scrollEl.dispatchEvent(offRailWheel)
      expect(offRailWheel.defaultPrevented).toBe(true)
      expect(currentSeq()).toBe('50')
      expect(Number.parseFloat(ctx.getByTestId('chat-scroll-rail-caret').style.top)).toBeGreaterThan(pressCaretBefore)
      expect(ctx.scrollEl.scrollTop).toBe(scrollTopBeforePressWheel)

      rail.dispatchEvent(makePointerEvent('pointercancel', { clientX: RAIL_LEFT - 80, clientY: y10 }))

      // 4. Thumb press + wheel on scrollEl suppresses transcript scroll.
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientX: RAIL_LEFT + 5, clientY: 12 }))
      const scrollTopBeforeThumbWheel = ctx.scrollEl.scrollTop
      const thumbWheel = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true })
      ctx.scrollEl.dispatchEvent(thumbWheel)
      expect(thumbWheel.defaultPrevented).toBe(true)
      expect(ctx.scrollEl.scrollTop).toBe(scrollTopBeforeThumbWheel)
      rail.dispatchEvent(makePointerEvent('pointercancel', { clientX: RAIL_LEFT + 5, clientY: 12 }))
    })
  })

  it('steps on the first page-mode wheel notch inside the hover lens even when railHeight is zero', () => {
    const ctx = renderRail()
    const rail = ctx.getByTestId('chat-scroll-rail')
    // Render outside withRailHeight so railHeight() stays 0 while getBoundingClientRect() returns RAIL_H.
    const y10 = railYOfSeq(10n, { minSeq: 1n, maxSeq: 100n }, RAIL_H, 24)!
    rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
    rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: y10 }))
    flushRaf()

    const currentSeq = () =>
      ctx.getAllByTestId('chat-rail-lens-row').find(r => r.dataset.current === 'true')?.dataset.seq
    expect(currentSeq()).toBe('10')

    const pageWheel = new WheelEvent('wheel', {
      deltaY: 1,
      deltaMode: 2,
      bubbles: true,
      cancelable: true,
    })
    ctx.getByTestId('chat-rail-lens').dispatchEvent(pageWheel)
    expect(pageWheel.defaultPrevented).toBe(true)
    expect(currentSeq()).toBe('50')
  })

  it('keeps the lens open and rail lit while crossing the gutter into the lens, then fades after leaving', () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: false })
      const rail = ctx.getByTestId('chat-scroll-rail')

      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: 198 }))
      flushRaf()
      expect(ctx.getByTestId('chat-rail-lens')).toBeTruthy()
      expect(rail.classList.contains(styles.railIdle)).toBe(false)

      // Leave rail and cross gutter into the lens card within the 180ms bridge delay.
      rail.dispatchEvent(makePointerEvent('pointerleave', { pointerType: 'mouse' }))
      vi.advanceTimersByTime(100)
      const lensCard = ctx.getByTestId('chat-rail-lens')
      lensCard.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      vi.advanceTimersByTime(300)
      expect(ctx.getByTestId('chat-rail-lens')).toBeTruthy()
      expect(rail.classList.contains(styles.railIdle)).toBe(false)

      // Leave the lens card -> closes after LENS_HOVER_CLOSE_DELAY_MS and rail regains railIdle.
      lensCard.dispatchEvent(makePointerEvent('pointerleave', { pointerType: 'mouse' }))
      vi.advanceTimersByTime(LENS_HOVER_CLOSE_DELAY_MS - 1)
      expect(ctx.getByTestId('chat-rail-lens')).toBeTruthy()

      vi.advanceTimersByTime(1)
      expect(ctx.queryByTestId('chat-rail-lens')).toBeNull()
      expect(rail.classList.contains(styles.railIdle)).toBe(true)
    })
  })

  it('removes the rail and cancels a live scrub when hidden turns true', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      const rail = ctx.getByTestId('chat-scroll-rail')
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
      expect(ctx.getByTestId('chat-rail-lens')).toBeTruthy()

      ctx.setHidden(true)
      expect(ctx.queryByTestId('chat-scroll-rail')).toBeNull()
      expect(ctx.jumpTo).not.toHaveBeenCalled()
    })
  })

  it('marks the root element aria-hidden', () => {
    withRailHeight(() => {
      const ctx = renderRail()
      expect(ctx.getByTestId('chat-scroll-rail').getAttribute('aria-hidden')).toBe('true')
    })
  })

  it('isolates touch enter/leave from mouse hover hold', () => {
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: false })
      const rail = ctx.getByTestId('chat-scroll-rail')
      expect(rail.classList.contains(styles.railIdle)).toBe(true)

      // Touch pointerenter must not pin the rail lit.
      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'touch' }))
      expect(rail.classList.contains(styles.railIdle)).toBe(true)

      // Mouse pointerenter pins it lit, and a touch pointerleave must not clear that hold.
      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      expect(rail.classList.contains(styles.railIdle)).toBe(false)
      rail.dispatchEvent(makePointerEvent('pointerleave', { pointerType: 'touch' }))
      expect(rail.classList.contains(styles.railIdle)).toBe(false)

      rail.dispatchEvent(makePointerEvent('pointerleave', { pointerType: 'mouse' }))
      expect(rail.classList.contains(styles.railIdle)).toBe(true)
    })
  })

  it('re-arms onActivity on the falling edge after drag/cancel/release, and suppresses it on hide', async () => {
    let resolveJump!: (v: boolean) => void
    let ctx!: ReturnType<typeof renderRail>
    withRailHeight(() => {
      ctx = renderRail({
        scrollActive: false,
        jumpToImpl: () => new Promise<boolean>((r) => { resolveJump = r }),
      })
      const rail = ctx.getByTestId('chat-scroll-rail')
      // Light rail and start a track scrub; then let scrollActive go false while dragging.
      ctx.setScrollActive(true)
      rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
      ctx.setScrollActive(false)
      ctx.onActivity.mockClear()

      // Release starts the hold; heldLit stays true so onActivity has not fired yet.
      rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
      expect(ctx.onActivity).not.toHaveBeenCalled()
    })

    // Once the jump settles and one frame passes, heldLit drops -> falling-edge onActivity re-arms fade tail.
    resolveJump(true)
    await settle()
    flushRaf()
    expect(ctx.onActivity).toHaveBeenCalledTimes(1)

    // Hiding while hovered suppresses the falling-edge onActivity.
    const rail = ctx.getByTestId('chat-scroll-rail')
    rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
    ctx.onActivity.mockClear()
    ctx.setHidden(true)
    expect(ctx.onActivity).not.toHaveBeenCalled()
  })

  it('disconnects ResizeObserver and clears hovered state when hidden turns true', () => {
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: false })
      const rail = ctx.getByTestId('chat-scroll-rail')
      const ro = lastResizeObserver!
      rail.dispatchEvent(makePointerEvent('pointerenter', { pointerType: 'mouse' }))
      expect(rail.classList.contains(styles.railIdle)).toBe(false)

      ctx.setHidden(true)
      expect(ro.disconnect).toHaveBeenCalled()

      // Showing again returns faded because hovered was cleared on hide.
      ctx.setHidden(false)
      expect(ctx.getByTestId('chat-scroll-rail').classList.contains(styles.railIdle)).toBe(true)
    })
  })

  it('clears the pinned caret/thumb when navigator.jumpTo rejects or throws synchronously', async () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      let ctxReject!: ReturnType<typeof renderRail>
      withRailHeight(() => {
        ctxReject = renderRail({
          jumpToImpl: () => Promise.reject(new Error('seek failed')),
        })
        const rail = ctxReject.getByTestId('chat-scroll-rail')
        rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
        rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
      })
      await settle()
      flushRaf()
      expect(ctxReject.queryByTestId('chat-scroll-rail-caret')).toBeNull()

      let ctxThrow!: ReturnType<typeof renderRail>
      withRailHeight(() => {
        ctxThrow = renderRail({
          jumpToImpl: () => {
            throw new Error('sync throw')
          },
        })
        const rail = ctxThrow.getByTestId('chat-scroll-rail')
        rail.dispatchEvent(makePointerEvent('pointerdown', { clientY: 200 }))
        rail.dispatchEvent(makePointerEvent('pointerup', { clientY: 200 }))
      })
      await settle()
      flushRaf()
      expect(ctxThrow.queryByTestId('chat-scroll-rail-caret')).toBeNull()
      expect(warnSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      warnSpy.mockRestore()
    }
  })

  it('normalizes line-mode and page-mode wheel deltas, forwards WheelEvent to scrollEl, and relights a faded rail', () => {
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: false })
      const rail = ctx.getByTestId('chat-scroll-rail')
      const forwarded: WheelEvent[] = []
      ctx.scrollEl.addEventListener('wheel', ev => forwarded.push(ev as WheelEvent))

      const startTop = ctx.scrollEl.scrollTop
      rail.dispatchEvent(new WheelEvent('wheel', { deltaY: 3, deltaMode: 1, cancelable: true }))
      expect(ctx.scrollEl.scrollTop).toBe(startTop + 3 * 16)
      expect(ctx.onActivity).toHaveBeenCalledTimes(1)

      rail.dispatchEvent(new WheelEvent('wheel', { deltaY: 1, deltaMode: 2, cancelable: true }))
      expect(ctx.scrollEl.scrollTop).toBe(startTop + 3 * 16 + 400)
      expect(forwarded).toHaveLength(2)
      expect(forwarded[0]!.deltaMode).toBe(1)
      expect(forwarded[1]!.deltaMode).toBe(2)
    })
  })

  it('relights via pointermove only while idle and establishes hovered under a stationary mouse cursor', () => {
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: false })
      const rail = ctx.getByTestId('chat-scroll-rail')
      expect(rail.classList.contains(styles.railIdle)).toBe(true)

      // First mouse move while faded: sets hovered and fires onActivity once.
      rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: 150 }))
      expect(rail.classList.contains(styles.railIdle)).toBe(false)
      expect(ctx.onActivity).toHaveBeenCalledTimes(1)

      // Subsequent moves while already lit do not spam onActivity.
      rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: 180 }))
      rail.dispatchEvent(makePointerEvent('pointermove', { pointerType: 'mouse', clientY: 210 }))
      expect(ctx.onActivity).toHaveBeenCalledTimes(1)
    })
  })

  it('elevates the rail shell stacking class while the lens is active and clears it when dismissed', () => {
    withRailHeight(() => {
      const ctx = renderRail({ scrollActive: true })
      const rail = ctx.getByTestId('chat-scroll-rail')
      const shell = rail.parentElement!
      expect(shell.classList.contains(styles.railShellActive)).toBe(false)

      rail.dispatchEvent(makePointerEvent('pointerdown', { pointerType: 'mouse', clientY: 200 }))
      expect(shell.classList.contains(styles.railShellActive)).toBe(true)

      rail.dispatchEvent(makePointerEvent('pointerup', { pointerType: 'mouse', clientY: 200 }))
      expect(shell.classList.contains(styles.railShellActive)).toBe(false)
    })
  })

  it('renders search match ticks inside .railTrack via railYOfSeq without recomputing landmark layout memo', () => {
    const layoutSpy = vi.spyOn(railLayout, 'layoutRail')
    try {
      withRailHeight(() => {
        const range: RailRange = { minSeq: 1n, maxSeq: 100n }
        const ctx = renderRail({ range })
        const track = ctx.getByTestId('chat-scroll-rail-track')
        const marksBefore = ctx.getAllByTestId('chat-scroll-rail-mark')
        const layoutCallsAfterMount = layoutSpy.mock.calls.length

        // Updating searchMatchSeqs and activeSearchMatchSeq renders ticks inside .railTrack
        // at exact railYOfSeq coordinates without re-running layoutRail or recreating mark nodes.
        ctx.setSearchMatchSeqs([20n, 60n, 85n])
        ctx.setActiveSearchMatchSeq(60n)

        expect(layoutSpy).toHaveBeenCalledTimes(layoutCallsAfterMount)
        const marksAfter = ctx.getAllByTestId('chat-scroll-rail-mark')
        expect(marksAfter).toHaveLength(marksBefore.length)
        for (let i = 0; i < marksBefore.length; i++) {
          expect(marksAfter[i]).toBe(marksBefore[i])
        }

        const ticks = ctx.getAllByTestId('chat-scroll-rail-search-tick')
        expect(ticks).toHaveLength(3)
        for (const tick of ticks) {
          expect(track.contains(tick)).toBe(true)
        }
        const expectedSeqs = [20n, 60n, 85n]
        for (let i = 0; i < expectedSeqs.length; i++) {
          const seq = expectedSeqs[i]!
          const expectedTop = railYOfSeq(seq, range, RAIL_H, 24)!
          expect(ticks[i]!.dataset.seq).toBe(seq.toString())
          expect(Number.parseFloat(ticks[i]!.style.top)).toBeCloseTo(expectedTop, 2)
          expect(ticks[i]!.dataset.active).toBe(seq === 60n ? 'true' : undefined)
        }

        // Moving activeSearchMatchSeq updates data-active without recomputing landmark layout.
        ctx.setActiveSearchMatchSeq(85n)
        expect(layoutSpy).toHaveBeenCalledTimes(layoutCallsAfterMount)
        const updatedTicks = ctx.getAllByTestId('chat-scroll-rail-search-tick')
        expect(updatedTicks.map(t => t.dataset.active)).toEqual([undefined, undefined, 'true'])
      })
    }
    finally {
      layoutSpy.mockRestore()
    }
  })
})
