import type { Accessor } from 'solid-js'
import type { PreparedGeometry, RailRange, ThumbPx } from './chatScrollRailGeometry'
import type { RailScrollMetrics } from './chatScrollRailMetrics'
import type { ChatNavigator } from './timeline/chatNavigator'
import type { TimelineEntry } from './timeline/landmark'
import type { RailLayout } from './timeline/railLayout'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { createEffect, createMemo, createSignal, For, Index, onCleanup, Show } from 'solid-js'
import { clampScrollTop } from './chatScrollGeometry'
import * as styles from './ChatScrollRail.css'
import { createDragReleaseHold } from './chatScrollRailDragHold'
import {
  centerAxisY,
  computeSeqThumb,
  dragThumbPx,
  fixedThumbHeightPx,
  projectThumbPx,
  safeSeqDeltaNumber,
  seqSpan,
} from './chatScrollRailGeometry'
import { LANDMARK_PRESENTATION } from './timeline/landmarkPresentation'
import { EMPTY_LAYOUT, layoutRail, railLayoutsEqual, railYOfSeq } from './timeline/railLayout'
import { RailLens } from './timeline/RailLens'
import { createRailScrub, LENS_WHEEL_STEP_PX, wheelDeltaPx } from './timeline/railScrub'

/** Fixed thumb height so the rail shows position without encoding viewport size. */
const THUMB_HEIGHT_PX = 24

export interface ChatScrollRailProps {
  scrollEl: HTMLDivElement | undefined
  /** The prepared geometry of the loaded rows. ChatView builds it once (see U11). */
  prepared: Accessor<PreparedGeometry>
  /** The sampled scroll metrics. ChatView creates the sampler once (see U11). */
  metrics: Accessor<RailScrollMetrics>
  range: RailRange
  entries: readonly TimelineEntry[]
  returnPointSeq: bigint | undefined
  nowMs: number
  hidden: boolean
  scrollActive: boolean
  onActivity?: () => void
  hasMoreOlder: boolean
  hasMoreNewer: boolean
  navigator: Pick<ChatNavigator, 'jumpTo' | 'restoreOrigin'>
  scrollState: () => SavedViewportScroll | undefined
  previewScrollTo: (top: number) => void
  onSeekInterrupt?: () => void
  labelFor: (seq: bigint) => string | undefined
  warmLabels: (seqs: readonly bigint[]) => void
  /** Optional search-match sequence numbers rendered as a lightweight tick overlay. */
  searchMatchSeqs?: readonly bigint[] | undefined
  /** Currently active search-match sequence number highlighted on the rail. */
  activeSearchMatchSeq?: bigint | undefined
}

function densityClass(level: 1 | 2 | 3, hasError: boolean): string {
  if (hasError)
    return `${styles.densityCell} ${styles.densityError}`
  const levelClass = level === 1
    ? styles.densityLevel1
    : level === 2
      ? styles.densityLevel2
      : styles.densityLevel3
  return `${styles.densityCell} ${levelClass}`
}

export function ChatScrollRail(props: ChatScrollRailProps) {
  const [railHeight, setRailHeight] = createSignal(0)
  const [hovered, setHovered] = createSignal(false)

  let railEl: HTMLDivElement | undefined
  let railResizeObserver: ResizeObserver | undefined

  const dragHold = createDragReleaseHold()

  const thumbHeightNow = createMemo(() => fixedThumbHeightPx(railHeight(), THUMB_HEIGHT_PX))

  const layout = createMemo<RailLayout>(
    () => layoutRail(props.entries, props.range, railHeight(), thumbHeightNow()),
    EMPTY_LAYOUT,
    { equals: railLayoutsEqual },
  )

  const readLinePx = createMemo<number | null>(() => {
    const seq = props.returnPointSeq
    if (seq === undefined)
      return null
    return railYOfSeq(seq, props.range, railHeight(), thumbHeightNow())
  })

  const commitJump = (seq: bigint, origin: SavedViewportScroll | undefined): Promise<boolean> => {
    const failed = (err: unknown): boolean => {
      console.warn('chat scroll rail: jump failed', {
        seq: seq.toString(),
        err,
      })
      return false
    }
    try {
      const options = origin !== undefined
        ? { origin }
        : undefined
      return Promise.resolve(props.navigator.jumpTo(seq, options)).then(scrolled => scrolled === true, failed)
    }
    catch (err) {
      return Promise.resolve(failed(err))
    }
  }

  // Indirection breaks the mutual reference between `scrub` (which reads the
  // displayed thumb geometry at pointerdown) and `displayedThumbPx` (which reads
  // `scrub.state()` and `scrub.heldPart()`).
  let readDisplayedThumbPx: () => ThumbPx | null = () => null

  const scrub = createRailScrub({
    el: () => railEl,
    entries: () => props.entries,
    range: () => props.range,
    railHeightPx: railHeight,
    thumbHeightPx: thumbHeightNow,
    thumbPx: () => readDisplayedThumbPx(),
    prepared: () => props.prepared(),
    windowFirstSeq: () => props.prepared().geo.items[0]?.seq,
    windowLastSeq: () => props.prepared().geo.items.at(-1)?.seq,
    scrollState: () => props.scrollState(),
    previewScrollTo: top => props.previewScrollTo(top),
    onSeekInterrupt: () => props.onSeekInterrupt?.(),
    commit: commitJump,
    restoreOrigin: origin => props.navigator.restoreOrigin(origin),
    hold: dragHold,
    warmLabels: seqs => props.warmLabels(seqs),
  })

  const heldFractionFor = (part: 'thumb' | 'caret'): number | null => {
    const held = dragHold.fraction()
    return held !== null && scrub.heldPart() === part
      ? held
      : null
  }

  const isThumbOverridden = () =>
    scrub.state()?.kind === 'thumb'
    || heldFractionFor('thumb') !== null

  const thumbRect = createMemo(() => {
    if (isThumbOverridden())
      return null
    const m = props.metrics()
    return computeSeqThumb(props.prepared(), {
      contentTop: m.contentTop,
      clientHeight: m.clientHeight,
      minSeq: props.range.minSeq,
      maxSeq: props.range.maxSeq,
      hasMoreOlder: props.hasMoreOlder,
      hasMoreNewer: props.hasMoreNewer,
      distFromBottomPx: m.dist,
    })
  })

  const displayedThumbPx = createMemo<ThumbPx | null>(() => {
    const rh = railHeight()
    if (rh <= 0)
      return null
    const st = scrub.state()
    if (st?.kind === 'thumb')
      return dragThumbPx(st.fraction, rh, thumbHeightNow())
    const held = heldFractionFor('thumb')
    if (held !== null)
      return dragThumbPx(held, rh, thumbHeightNow())
    const rect = thumbRect()
    if (!rect)
      return null
    return projectThumbPx(rect, rh, THUMB_HEIGHT_PX)
  })
  readDisplayedThumbPx = displayedThumbPx

  const caretPx = createMemo<number | null>(() => {
    const rh = railHeight()
    if (rh <= 0)
      return null
    const st = scrub.state()
    if (st && st.kind === 'track')
      return centerAxisY(st.fraction, rh, thumbHeightNow())
    const held = heldFractionFor('caret')
    if (held !== null)
      return centerAxisY(held, rh, thumbHeightNow())
    return null
  })

  const lensAnchorPx = createMemo(() => {
    const st = scrub.state()
    if (!st)
      return 0
    return centerAxisY(st.lensFraction, railHeight(), thumbHeightNow())
  })

  const lensPosition = createMemo<{ row: number, total: number } | undefined>(() => {
    const st = scrub.state()
    if (!st || st.target.kind !== 'position')
      return undefined
    const spanMetrics = seqSpan(props.range)
    if (spanMetrics === null)
      return undefined
    const offset = safeSeqDeltaNumber(st.target.seq - props.range.minSeq)
    if (offset === null)
      return undefined
    return { row: offset + 1, total: spanMetrics.span }
  })

  const hidden = () => props.hidden

  const heldLit = createMemo(() => scrub.state() !== null || dragHold.fraction() !== null || hovered())

  const idle = createMemo(() => !props.scrollActive && !heldLit())

  let wasHeldLit = false
  createEffect(() => {
    const lit = heldLit()
    if (wasHeldLit && !lit && !hidden())
      props.onActivity?.()
    wasHeldLit = lit
  })

  const disconnectRail = () => {
    scrub.cancel()
    railResizeObserver?.disconnect()
    railResizeObserver = undefined
    railEl = undefined
    setRailHeight(0)
    setHovered(false)
  }

  createEffect(() => {
    if (hidden())
      disconnectRail()
  })

  const setRailRef = (el: HTMLDivElement) => {
    railResizeObserver?.disconnect()
    railEl = el
    const ro = new ResizeObserver(() => setRailHeight(el.clientHeight))
    railResizeObserver = ro
    ro.observe(el)
    setRailHeight(el.clientHeight)
  }

  const revealIfFaded = () => {
    const faded = idle()
    props.onActivity?.()
    return faded
  }

  const onRailPointerDown = (event: PointerEvent) => {
    if (event.button !== 0)
      return
    if (revealIfFaded())
      return
    if (!railEl || hidden())
      return
    // Claim the press on a lit rail before testing whether another scrub is already live.
    event.preventDefault()
    scrub.press(event)
  }

  const onRailWheel = (event: WheelEvent) => {
    const el = props.scrollEl
    if (!el)
      return
    props.onActivity?.()
    el.dispatchEvent(new WheelEvent('wheel', {
      bubbles: true,
      cancelable: false,
      ctrlKey: event.ctrlKey,
      shiftKey: event.shiftKey,
      altKey: event.altKey,
      metaKey: event.metaKey,
      deltaX: event.deltaX,
      deltaY: event.deltaY,
      deltaZ: event.deltaZ,
      deltaMode: event.deltaMode,
    }))
    el.scrollTop = clampScrollTop(el, el.scrollTop + wheelDeltaPx(event, el.clientHeight))
    event.preventDefault()
  }

  onCleanup(() => {
    disconnectRail()
  })

  return (
    <Show when={!hidden()}>
      <div
        class={`${styles.railShell}${scrub.state() !== null
          ? ` ${styles.railShellActive}`
          : ''}`}
        aria-hidden="true"
      >
        <div
          ref={setRailRef}
          class={`${styles.rail}${idle()
            ? ` ${styles.railIdle}`
            : ''}`}
          data-testid="chat-scroll-rail"
          aria-hidden="true"
          onPointerDown={onRailPointerDown}
          onPointerEnter={(event: PointerEvent) => {
            if (event.pointerType !== 'mouse')
              return
            setHovered(true)
            props.onActivity?.()
            scrub.enter()
          }}
          onPointerLeave={(event: PointerEvent) => {
            if (event.pointerType !== 'mouse')
              return
            setHovered(false)
            scrub.leave()
          }}
          onPointerMove={(event: PointerEvent) => {
            const wasIdle = idle()
            const pressing = scrub.state()?.phase === 'press'
            if (!pressing && event.pointerType === 'mouse')
              setHovered(true)
            if (wasIdle)
              props.onActivity?.()
            if (!pressing && event.pointerType === 'mouse' && !hidden())
              scrub.hover(event)
          }}
          onWheel={onRailWheel}
        >
          <div
            class={styles.railTrack}
            data-testid="chat-scroll-rail-track"
          >
            <Index each={layout().density}>
              {cell => (
                <div
                  class={densityClass(cell().level, cell().hasError)}
                  data-testid="chat-scroll-rail-density"
                  data-level={cell().level}
                  data-error={cell().hasError
                    ? 'true'
                    : undefined}
                  style={{ top: `${cell().topPx}px` }}
                />
              )}
            </Index>

            <Show when={displayedThumbPx()}>
              {tp => (
                <div
                  class={`${styles.thumb}${isThumbOverridden()
                    ? ` ${styles.thumbDragging}`
                    : ''}`}
                  data-testid="chat-scroll-rail-thumb"
                  style={{ top: `${tp().topPx}px`, height: `${tp().heightPx}px` }}
                />
              )}
            </Show>

            <Index each={layout().marks}>
              {mark => (
                <div
                  class={`${styles.mark} ${mark().lane === 'reader'
                    ? styles.markReader
                    : styles.markAttention}`}
                  data-testid="chat-scroll-rail-mark"
                  data-lane={mark().lane}
                  data-role={mark().role}
                  data-count={mark().count}
                  data-seq={mark().firstSeq.toString()}
                  style={{
                    'top': `${mark().topPx}px`,
                    'background-color': `var(${LANDMARK_PRESENTATION[mark().role].tone})`,
                  }}
                />
              )}
            </Index>

            <For each={layout().dayTicksPx}>
              {y => (
                <div
                  class={styles.dayTick}
                  data-testid="chat-scroll-rail-day-tick"
                  style={{ top: `${y}px` }}
                />
              )}
            </For>

            <For each={props.searchMatchSeqs ?? []}>
              {(seq) => {
                const topPx = () => railYOfSeq(seq, props.range, railHeight(), thumbHeightNow())
                const isActive = () => props.activeSearchMatchSeq === seq
                return (
                  <Show when={topPx() !== null}>
                    <div
                      class={styles.searchTick}
                      classList={{ [styles.searchTickActive]: isActive() }}
                      data-testid="chat-scroll-rail-search-tick"
                      data-active={isActive() ? 'true' : undefined}
                      data-seq={seq.toString()}
                      style={{ top: `${topPx()!}px` }}
                    />
                  </Show>
                )
              }}
            </For>

            <Show when={readLinePx() !== null}>
              <div
                class={styles.readLine}
                data-testid="chat-scroll-rail-read-line"
                style={{ top: `${readLinePx()!}px` }}
              />
            </Show>

            <Show when={caretPx() !== null}>
              <div
                class={styles.caret}
                data-testid="chat-scroll-rail-caret"
                style={{ top: `${caretPx()!}px` }}
              />
            </Show>
          </div>
        </div>

        <Show when={scrub.state()}>
          {st => (
            <RailLens
              state={st()}
              anchorPx={lensAnchorPx()}
              railHeightPx={railHeight()}
              labelFor={props.labelFor}
              nowMs={props.nowMs}
              position={lensPosition()}
              onSelectTarget={target => scrub.selectTarget(target)}
              onLensEnter={() => {
                props.onActivity?.()
                scrub.enter()
              }}
              onLensLeave={() => scrub.leave()}
              onLensWheel={(event) => {
                props.onActivity?.()
                if (scrub.stepWheel(wheelDeltaPx(event, railHeight() || LENS_WHEEL_STEP_PX)))
                  event.preventDefault()
              }}
            />
          )}
        </Show>
      </div>
    </Show>
  )
}
