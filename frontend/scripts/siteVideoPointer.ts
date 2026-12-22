import type { Page } from '@playwright/test'
import { copyFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { Resvg } from '@resvg/resvg-js'

interface Point {
  x: number
  y: number
}

export interface VideoPointerEvent extends Point {
  tMs: number
  /** `key` is a key press, at the position where the pointer rests. */
  kind: 'move' | 'click' | 'wheel' | 'key'
  glide: number
}

interface PointerCapture {
  position: () => Point | undefined
  setGliding: (gliding: boolean) => void
  finish: () => VideoPointerEvent[]
}

interface PointerCaptureWindow extends Window {
  __lmVideoPointer?: PointerCapture
}

/** Record input events without painting graphics into Chromium's screencast. */
export async function installVideoPointerCapture(page: Page, initialPosition?: Point): Promise<void> {
  await page.evaluate((initial) => {
    const win = window as PointerCaptureWindow
    win.__lmVideoPointer?.finish()
    const events: VideoPointerEvent[] = []
    let position = initial
    let nextGlide = 0
    let glide = 0

    const record = (kind: VideoPointerEvent['kind'], point: Point) => {
      events.push({
        ...point,
        tMs: performance.timeOrigin + performance.now(),
        kind,
        glide,
      })
    }
    if (position)
      record('move', position)
    const onMove = (event: MouseEvent) => {
      if (position?.x === event.clientX && position.y === event.clientY)
        return
      position = { x: event.clientX, y: event.clientY }
      record('move', position)
    }
    const onDown = (event: MouseEvent) => {
      position = { x: event.clientX, y: event.clientY }
      record('click', position)
    }
    const onWheel = (event: WheelEvent) => {
      const x = event.clientX > 0
        ? event.clientX
        : position?.x
      const y = event.clientY > 0
        ? event.clientY
        : position?.y
      if (x !== undefined && y !== undefined)
        record('wheel', { x, y })
    }
    const onKey = () => {
      if (position)
        record('key', position)
    }
    window.addEventListener('pointermove', onMove, { capture: true, passive: true })
    window.addEventListener('mousemove', onMove, { capture: true, passive: true })
    window.addEventListener('mousedown', onDown, { capture: true, passive: true })
    window.addEventListener('wheel', onWheel, { capture: true, passive: true })
    window.addEventListener('keydown', onKey, { capture: true, passive: true })

    win.__lmVideoPointer = {
      position: () => position,
      setGliding: (gliding) => {
        glide = gliding
          ? ++nextGlide
          : 0
        if (gliding && position)
          record('move', position)
      },
      finish: () => {
        window.removeEventListener('pointermove', onMove, { capture: true })
        window.removeEventListener('mousemove', onMove, { capture: true })
        window.removeEventListener('mousedown', onDown, { capture: true })
        window.removeEventListener('wheel', onWheel, { capture: true })
        window.removeEventListener('keydown', onKey, { capture: true })
        delete win.__lmVideoPointer
        return events
      },
    }
  }, initialPosition)
}

export function setVideoPointerGliding(page: Page, gliding: boolean): Promise<void> {
  return page.evaluate(value => (window as PointerCaptureWindow).__lmVideoPointer?.setGliding(value), gliding)
}

export function readVideoPointerPosition(page: Page): Promise<Point | undefined> {
  return page.evaluate(() => (window as PointerCaptureWindow).__lmVideoPointer?.position())
}

export function finishVideoPointerCapture(page: Page): Promise<VideoPointerEvent[]> {
  return page.evaluate(() => (window as PointerCaptureWindow).__lmVideoPointer?.finish() ?? [])
}

const CLICK_RIPPLE_MS = 340
const WHEEL_RIPPLE_MS = 280
/**
 * How long a tap of the touch style stays on screen, in playback milliseconds. Longer than a click,
 * because a phone has no cursor that leads the eye to the place of the tap.
 */
const TAP_MS = 800
/** The part of TAP_MS in which the fingertip holds at full opacity, before it fades. */
const TAP_HOLD_FRACTION = 0.5
export const DEFAULT_POINTER_GLIDE_MS = 300
export const POINTER_PIXELS_PER_MS = 2
const SPRITE_SIZE = 72
const CENTER = SPRITE_SIZE / 2

interface Ripple extends Point {
  kind: 'click' | 'wheel'
  /** The part of its lifetime that the pulse has shown: 0 when it starts, below 1 until it ends. */
  progress: number
}

/** How long a pulse stays on screen. A click of the touch style is a tap. */
function pulseLifetimeMs(kind: Ripple['kind'], style: PointerStyle): number {
  if (kind === 'wheel')
    return WHEEL_RIPPLE_MS
  return style === 'touch'
    ? TAP_MS
    : CLICK_RIPPLE_MS
}

interface PointerFrame {
  cursor: Point | undefined
  /** The opacity of the cursor while it fades out or in. Absent means fully opaque. */
  cursorOpacity?: number
  ripples: Ripple[]
}

/** How long the cursor takes to fade out after a key press, in playback milliseconds. */
export const CURSOR_HIDE_MS = 220
/** How long the cursor takes to fade in again at the next move, click, or wheel step. */
export const CURSOR_SHOW_MS = 160

/**
 * The opacity of the cursor over time. A key press hides the cursor, as an operating system does while
 * the user types: it fades out over CURSOR_HIDE_MS. The next move, click, or wheel step shows it again:
 * it fades in over CURSOR_SHOW_MS from the opacity that it reached. The returned function takes the
 * times of the output frames in increasing order.
 */
function cursorOpacityTimeline(events: readonly VideoPointerEvent[]): (tMs: number) => number {
  const segments: { tMs: number, from: number, visible: boolean }[] = []
  const opacityIn = (segment: typeof segments[number] | undefined, tMs: number) => {
    if (!segment)
      return 1
    return segment.visible
      ? Math.min(1, segment.from + (tMs - segment.tMs) / CURSOR_SHOW_MS)
      : Math.max(0, segment.from - (tMs - segment.tMs) / CURSOR_HIDE_MS)
  }
  for (const event of events) {
    const visible = event.kind !== 'key'
    const current = segments.at(-1)
    if ((current?.visible ?? true) === visible)
      continue
    segments.push({
      tMs: event.tMs,
      from: opacityIn(current, event.tMs),
      visible,
    })
  }
  let next = 0
  return (tMs) => {
    while (next < segments.length && segments[next]!.tMs <= tMs)
      ++next
    return opacityIn(segments[next - 1], tMs)
  }
}

/**
 * Sample cursor motion and ripples on the output frame clock. The cursor hides while the user types
 * (see cursorOpacityTimeline). `style` sets how long a click stays on screen (see pulseLifetimeMs).
 */
export function samplePointerFrames(events: readonly VideoPointerEvent[], durationMs: number, fps: number, style: PointerStyle = 'cursor'): PointerFrame[] {
  const maxLifetimeMs = Math.max(pulseLifetimeMs('click', style), pulseLifetimeMs('wheel', style))
  const positions = events.filter(event => event.kind === 'move' || event.kind === 'click')
  const pulses = events.filter((event): event is VideoPointerEvent & { kind: 'click' | 'wheel' } => event.kind === 'click' || event.kind === 'wheel')
  const opacityAt = cursorOpacityTimeline(events)
  const glides = new Map<number, { start: VideoPointerEvent, end: VideoPointerEvent }>()
  for (const position of positions) {
    if (position.glide === 0)
      continue
    const glide = glides.get(position.glide)
    if (glide)
      glide.end = position
    else
      glides.set(position.glide, { start: position, end: position })
  }
  let nextPosition = 0
  let nextPulse = 0
  let firstPulse = 0
  let displayedCursor: Point | undefined
  // Smoothstep peaks at 1.5 times the average glide speed.
  const maxStep = 1.5 * POINTER_PIXELS_PER_MS * 1000 / fps
  return Array.from({
    length: Math.ceil(durationMs * fps / 1000),
  }, (_, index) => {
    const tMs = index * 1000 / fps
    while (nextPosition < positions.length && positions[nextPosition]!.tMs <= tMs)
      ++nextPosition
    const last = positions[nextPosition - 1]
    const next = positions[nextPosition]
    let cursor = last && { x: last.x, y: last.y }
    if (last && next) {
      const glide = last.glide === next.glide
        ? glides.get(last.glide)
        : undefined
      const start = glide?.start ?? last
      const end = glide?.end ?? next
      // Playwright can move directly to a click target. Glide into the
      // recorded position and leave the click ripple at its original time.
      const distance = Math.hypot(end.x - start.x, end.y - start.y)
      const durationMs = Math.max(DEFAULT_POINTER_GLIDE_MS, distance / POINTER_PIXELS_PER_MS)
      const startMs = glide
        ? start.tMs
        : Math.max(start.tMs, end.tMs - durationMs)
      if (tMs > startMs && end.tMs > startMs) {
        const fraction = (tMs - startMs) / (end.tMs - startMs)
        const eased = fraction * fraction * (3 - 2 * fraction)
        cursor = {
          x: start.x + (end.x - start.x) * eased,
          y: start.y + (end.y - start.y) * eased,
        }
      }
    }
    if (displayedCursor && cursor) {
      const dx = cursor.x - displayedCursor.x
      const dy = cursor.y - displayedCursor.y
      const distance = Math.hypot(dx, dy)
      if (distance > maxStep)
        cursor = { x: displayedCursor.x + dx * maxStep / distance, y: displayedCursor.y + dy * maxStep / distance }
    }
    displayedCursor = cursor
    while (nextPulse < pulses.length && pulses[nextPulse]!.tMs <= tMs)
      ++nextPulse
    while (firstPulse < nextPulse && tMs - pulses[firstPulse]!.tMs >= maxLifetimeMs)
      ++firstPulse
    const ripples: Ripple[] = []
    for (let pulseIndex = firstPulse; pulseIndex < nextPulse; ++pulseIndex) {
      const { x, y, kind, tMs: started } = pulses[pulseIndex]!
      const progress = (tMs - started) / pulseLifetimeMs(kind, style)
      if (progress < 1)
        ripples.push({ x, y, kind, progress })
    }
    // Round the opacity, so that equal frames share one rasterized sprite.
    const cursorOpacity = Math.round(opacityAt(tMs) * 100) / 100
    if (!cursor || cursorOpacity >= 1)
      return { cursor, ripples }
    return cursorOpacity > 0
      ? { cursor, cursorOpacity, ripples }
      : { cursor: undefined, ripples }
  })
}

/** Evaluate the easing of the original ripple, cubic-bezier(0.22, 1, 0.36, 1). */
function rippleEase(progress: number): number {
  let low = 0
  let high = 1
  for (let step = 0; step < 12; ++step) {
    const t = (low + high) / 2
    const inverse = 1 - t
    const x = 3 * inverse * t * (0.22 * inverse + 0.36 * t) + t ** 3
    if (x < progress)
      low = t
    else
      high = t
  }
  return 1 - (1 - (low + high) / 2) ** 3
}

const CURSOR = `<svg x="${CENTER - 6}" y="${CENTER - 4}" width="33" height="33" viewBox="0 0 24 24" overflow="visible">
  <path filter="url(#shadow)" d="M4.5 3.2L19.2 12.1L12.6 13.7L9.3 19.8L4.5 3.2Z" fill="#0f172a" stroke="#fff" stroke-width="1.65" stroke-linejoin="round"/>
</svg>`

/**
 * How the overlay shows the pointer. `cursor` draws an arrow and click and wheel ripples. `touch` draws
 * no arrow, which a phone does not have, and draws each click as a tap (see tapSVG).
 */
export type PointerStyle = 'cursor' | 'touch'

/**
 * A tap: a fingertip, a translucent disc with a light rim, that holds and then fades over TAP_MS. A
 * mouse click's ripple spreads from it in its first CLICK_RIPPLE_MS, so a tap reads as a click does.
 */
function tapSVG(ripple: Ripple, layer: number): string {
  const elapsedMs = ripple.progress * TAP_MS
  const fade = Math.max(0, (ripple.progress - TAP_HOLD_FRACTION) / (1 - TAP_HOLD_FRACTION))
  const opacity = 1 - fade
  const radius = 16 + 4 * rippleEase(Math.min(1, elapsedMs / CLICK_RIPPLE_MS))
  const fingertip = `<circle cx="${CENTER}" cy="${layer * SPRITE_SIZE + CENTER}" r="${radius}" fill="#475569" fill-opacity="${(0.42 * opacity).toFixed(3)}" stroke="#ffffff" stroke-opacity="${(0.75 * opacity).toFixed(3)}" stroke-width="2"/>`
  return elapsedMs < CLICK_RIPPLE_MS
    ? fingertip + rippleSVG({ ...ripple, progress: elapsedMs / CLICK_RIPPLE_MS }, layer)
    : fingertip
}

/** The sprite of a click or a wheel step: a tap for a click of the touch style, else a ripple. */
function pulseSVG(ripple: Ripple, layer: number, style: PointerStyle): string {
  return style === 'touch' && ripple.kind === 'click'
    ? tapSVG(ripple, layer)
    : rippleSVG(ripple, layer)
}

function rippleSVG(ripple: Ripple, layer: number): string {
  const click = ripple.kind === 'click'
  const eased = rippleEase(ripple.progress)
  const scale = (click ? 0.35 : 0.5) * (1 - eased) + (click ? 1.45 : 1.5) * eased
  const color = click ? '#2563eb' : '#0ea5e9'
  const radius = (click ? 19.5 : 15) * scale
  const opacity = (click ? 0.95 : 0.85) * (1 - ripple.progress)
  return `<circle cx="${CENTER}" cy="${layer * SPRITE_SIZE + CENTER}" r="${radius}" opacity="${opacity}" fill="${color}" fill-opacity="${click ? 0.16 : 0.14}" stroke="${color}" stroke-width="${3 * scale}"/>`
}

interface PositionChange {
  frame: number
  value: number
}

function positionExpression(points: readonly PositionChange[], start = 0, end = points.length): string {
  if (end - start === 1)
    return String(points[start]!.value)
  const middle = Math.floor((start + end) / 2)
  return `if(lt(n,${points[middle]!.frame}),${positionExpression(points, start, middle)},${positionExpression(points, middle, end)})`
}

export interface PointerOverlayLayout {
  layers: ReadonlyArray<{ x: string, y: string }>
  spriteSize: number
}

export interface PointerOverlay extends PointerOverlayLayout {
  sequencePath: string
}

/** Rasterize small sprites and record their placement for each output frame. */
export function writePointerOverlay(workDir: string, frames: readonly PointerFrame[], scaleFactor: number, style: PointerStyle = 'cursor'): PointerOverlay {
  if (frames.length === 0)
    throw new RangeError('A pointer overlay requires at least one output frame.')
  const frameDir = join(workDir, 'pointer')
  mkdirSync(frameDir, { recursive: true })
  const layers = frames.reduce((max, frame) => Math.max(max, 1 + frame.ripples.length), 1)
  const spriteSize = Math.round(SPRITE_SIZE * scaleFactor)
  const placements = Array.from({ length: layers }, () => ({ x: [] as PositionChange[], y: [] as PositionChange[] }))
  let previousMarkup: string | undefined
  let previousImage: string | undefined
  for (const [index, frame] of frames.entries()) {
    const sprites: string[] = []
    for (const [layer, placement] of placements.entries()) {
      const point = layer === 0
        ? (style === 'touch'
            ? undefined
            : frame.cursor)
        : frame.ripples[layer - 1]
      const x = point
        ? Math.round(point.x * scaleFactor - spriteSize / 2)
        : -spriteSize
      const y = point
        ? Math.round(point.y * scaleFactor - spriteSize / 2)
        : 0
      // FFmpeg's overlay filter counts its first frame as one.
      const outputFrame = index + 1
      if (placement.x.at(-1)?.value !== x)
        placement.x.push({ frame: outputFrame, value: x })
      if (placement.y.at(-1)?.value !== y)
        placement.y.push({ frame: outputFrame, value: y })
      if (point) {
        // Keep the fractional part in the artwork after rounding its placement
        // to a device pixel. Slow motion still changes the antialiased edges.
        const offsetX = (point.x - CENTER - x / scaleFactor).toFixed(4)
        const offsetY = (point.y - CENTER - y / scaleFactor).toFixed(4)
        const sprite = layer > 0
          ? pulseSVG(frame.ripples[layer - 1]!, layer, style)
          : frame.cursorOpacity === undefined
            ? CURSOR
            : `<g opacity="${frame.cursorOpacity}">${CURSOR}</g>`
        sprites.push(`<g transform="translate(${offsetX} ${offsetY})">${sprite}</g>`)
      }
    }
    const markup = sprites.join('')
    const imagePath = join(frameDir, `frame_${String(index).padStart(6, '0')}.png`)
    if (previousImage && previousMarkup === markup) {
      copyFileSync(previousImage, imagePath)
    }
    else {
      const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${spriteSize}" height="${spriteSize * layers}" viewBox="0 0 ${SPRITE_SIZE} ${SPRITE_SIZE * layers}">
        <defs><filter id="shadow" x="-50%" y="-50%" width="200%" height="200%"><feDropShadow dy="2" stdDeviation="3" flood-opacity="0.38"/></filter></defs>
        ${markup}
      </svg>`
      // The cursor and ripples contain only paths and circles. Resvg scans
      // all installed fonts for each new frame unless we disable that scan.
      writeFileSync(imagePath, new Resvg(svg, {
        font: { loadSystemFonts: false },
      }).render().asPng())
      previousMarkup = markup
      previousImage = imagePath
    }
  }
  return {
    layers: placements.map(({ x, y }) => ({
      x: positionExpression(x),
      y: positionExpression(y),
    })),
    spriteSize,
    sequencePath: join(frameDir, 'frame_%06d.png'),
  }
}
