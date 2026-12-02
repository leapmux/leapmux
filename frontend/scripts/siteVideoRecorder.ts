import type { CDPSession, Locator, Page } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { execFile } from 'node:child_process'
import { copyFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { promisify } from 'node:util'

const execFileAsync = promisify(execFile)

export interface ViewportSize {
  width: number
  height: number
}

export interface Rect {
  x: number
  y: number
  width: number
  height: number
}

/**
 * Camera crop rectangle in CSS viewport coordinates.
 *
 * Invariants:
 *   0 <= x <= viewport.width - width
 *   0 <= y <= viewport.height - height
 *   width / height === viewport.width / viewport.height
 *   zoom = viewport.width / width >= 1
 */
export interface CameraFrame {
  x: number
  y: number
  width: number
  height: number
}

export interface CameraKeyframe {
  tMs: number
  frame: CameraFrame
}

/** Default smooth camera pan/zoom transition duration in milliseconds. */
export const DEFAULT_ZOOM_TRANSITION_MS = 550
/**
 * Default pause after a camera transition finishes before returning to the
 * caller, so CDP screencast frames settle and the viewer sees the framed
 * target before the pointer moves or clicks.
 */
export const DEFAULT_ZOOM_SETTLE_MS = 350
/** Default pointer glide duration for moves, hovers, and clicks. */
export const DEFAULT_POINTER_GLIDE_MS = 300
/** Default pause after the pointer lands on a target and before clicking. */
export const DEFAULT_PRE_CLICK_PAUSE_MS = 100

export interface ZoomOptions {
  /** Margin in CSS pixels around the target box (default: 56). */
  padding?: number
  /** Upper limit on zoom factor so zoomed crops stay sharp on 2x sources (default: 1.85). */
  maxZoom?: number
  /** Lower limit on zoom factor (default: 1.0). */
  minZoom?: number
  /** Smooth pan/zoom transition duration in milliseconds (default: 550). */
  transitionMs?: number
  /**
   * Pause after the transition finishes before returning when
   * `waitForTransition` is true (default: 350). Pass 0 to return immediately
   * when the transition ends.
   */
  settleMs?: number
  /** Wait for the transition and settle pause before returning (default: true). */
  waitForTransition?: boolean
}

/** Resolve camera transition and caller wait durations from `ZoomOptions`. */
export function resolveZoomWaitMs(
  options: Pick<ZoomOptions, 'transitionMs' | 'settleMs' | 'waitForTransition'> = {},
): { transitionMs: number, waitMs: number } {
  const transitionMs = Math.max(0, options.transitionMs ?? DEFAULT_ZOOM_TRANSITION_MS)
  const settleMs = Math.max(0, options.settleMs ?? DEFAULT_ZOOM_SETTLE_MS)
  const waitMs = (options.waitForTransition ?? true)
    ? transitionMs + settleMs
    : 0
  return { transitionMs, waitMs }
}

/**
 * The files that one recording writes. The site serves the small clip to an element that shows
 * at most as many pixels as that clip holds, and the large one to every other element.
 */
export interface RecorderOutputs {
  /** The clip at the capture size: the viewport times the scale factor. */
  largeVideo: string
  /** The clip at the size of the CSS viewport. */
  smallVideo: string
  /**
   * Frame 0 as a PNG at the capture size. The page shows it before the clip plays, and the clip
   * starts and ends with the same frame, so the change from the poster to the clip is invisible.
   */
  poster: string
}

export interface RecorderOptions {
  /** Temporary directory for captured lossless PNG frames and concat manifest. */
  workDir: string
  /** Logical CSS viewport size. */
  viewport: ViewportSize
  /** Device pixel ratio of the recording browser (default: 2). */
  scaleFactor?: number
  /** Constant output framerate in frames per second (default: 30). */
  fps?: number
  /**
   * H.264 Constant Rate Factor of each clip (default: 12). Lower values preserve crisp 1px UI text
   * and thin borders during pan/zoom transitions.
   */
  crf?: number
  /**
   * x264 preset (default: 'veryslow'). At an equal factor it writes a file that is a fifth
   * smaller than the file of 'slow', and it costs some seconds for each clip.
   */
  preset?: string
  /**
   * Duration in milliseconds of the smooth crossfade appended at the end of the
   * clip back to frame 0 so HTML `<video loop>` loops seamlessly (default: 1000;
   * pass 0 to disable).
   */
  loopCrossfadeMs?: number
  /** Inject the crisp vector demo cursor and click/wheel pulse overlay (default: true). */
  showCursor?: boolean
  /** Starting logical pointer coordinates before the first move (default: viewport center). */
  initialPointer?: { x: number, y: number }
}

interface CapturedFrame {
  path: string
  tMs: number
}

export interface ZoompanExpressions {
  z: string
  x: string
  y: string
}

export interface EncodeOptions {
  /** The concat manifest of the captured frames. */
  manifestPath: string
  /** Frame 0, which the loop crossfade returns to. */
  firstFramePath: string
  fps: number
  /** The size of the output in pixels. */
  width: number
  height: number
  /** The size of the captured source PNG frames in pixels (defaults to output size). */
  sourceWidth?: number
  sourceHeight?: number
  durationSec: number
  loopCrossfadeSec: number
  zoompan: ZoompanExpressions
  crf: number
  preset: string
  outPath: string
}

export interface VideoFilterGraphOptions {
  fps: number
  width: number
  height: number
  /** The size of the captured source PNG frames in pixels (defaults to output size). */
  sourceWidth?: number
  sourceHeight?: number
  durationSec: number
  loopCrossfadeSec: number
  zoompan: ZoompanExpressions
}

const EPSILON = 1e-4

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value))
}

function formatNum(value: number): string {
  const rounded = Math.abs(value) < 1e-6
    ? 0
    : Number(value.toFixed(4))
  return String(rounded)
}

/** Return the full-viewport camera frame (zoom 1.0, origin 0,0). */
export function fullCameraFrame(viewport: ViewportSize): CameraFrame {
  return {
    x: 0,
    y: 0,
    width: viewport.width,
    height: viewport.height,
  }
}

/**
 * Compute a clamped camera frame focused on `target` that preserves the exact
 * viewport aspect ratio and stays within `[0, viewport.width] x [0, viewport.height]`.
 */
export function computeTargetCameraFrame(
  viewport: ViewportSize,
  target: Rect,
  options: Pick<ZoomOptions, 'padding' | 'maxZoom' | 'minZoom'> = {},
): CameraFrame {
  const padding = Math.max(0, options.padding ?? 56)
  const minZoom = Math.max(1, options.minZoom ?? 1)
  const maxZoom = Math.max(minZoom, options.maxZoom ?? 1.85)

  const paddedWidth = Math.max(1, target.width + padding * 2)
  const paddedHeight = Math.max(1, target.height + padding * 2)
  const fitZoom = Math.min(viewport.width / paddedWidth, viewport.height / paddedHeight)
  const zoom = clamp(fitZoom, minZoom, maxZoom)

  const width = viewport.width / zoom
  const height = viewport.height / zoom
  const centerX = target.x + target.width / 2
  const centerY = target.y + target.height / 2

  return {
    x: clamp(centerX - width / 2, 0, Math.max(0, viewport.width - width)),
    y: clamp(centerY - height / 2, 0, Math.max(0, viewport.height - height)),
    width,
    height,
  }
}

function smoothstep(u: number): number {
  const c = clamp(u, 0, 1)
  return c * c * (3 - 2 * c)
}

/**
 * Evaluate the interpolated camera frame at time `tMs` using cubic smoothstep
 * interpolation on `(x, y, width, height)`.
 *
 * Because every endpoint lies inside `[0, W] x [0, H]` with exact aspect ratio
 * `W / H`, every convex combination preserves both limits and aspect ratio.
 */
export function evaluateCameraAt(
  keyframes: readonly CameraKeyframe[],
  viewport: ViewportSize,
  tMs: number,
): CameraFrame {
  if (keyframes.length === 0)
    return fullCameraFrame(viewport)
  const first = keyframes[0]!
  if (tMs <= first.tMs || keyframes.length === 1)
    return first.frame
  const last = keyframes[keyframes.length - 1]!
  if (tMs >= last.tMs)
    return last.frame

  for (let i = 0; i < keyframes.length - 1; i++) {
    const a = keyframes[i]!
    const b = keyframes[i + 1]!
    if (tMs >= a.tMs && tMs <= b.tMs) {
      const span = b.tMs - a.tMs
      if (span <= 0)
        return b.frame
      const s = smoothstep((tMs - a.tMs) / span)
      return {
        x: a.frame.x + (b.frame.x - a.frame.x) * s,
        y: a.frame.y + (b.frame.y - a.frame.y) * s,
        width: a.frame.width + (b.frame.width - a.frame.width) * s,
        height: a.frame.height + (b.frame.height - a.frame.height) * s,
      }
    }
  }
  return last.frame
}

function buildPiecewiseScalarExpr(
  points: ReadonlyArray<{ frameIndex: number, value: number }>,
): string {
  if (points.length === 0)
    return '0'
  if (points.length === 1)
    return formatNum(points[0]!.value)

  // Collapse consecutive identical-time or no-op points before building the
  // nested if(...) chain so ffmpeg expressions stay compact.
  const normalized: Array<{ frameIndex: number, value: number }> = []
  for (const pt of points) {
    const prev = normalized[normalized.length - 1]
    if (prev && pt.frameIndex <= prev.frameIndex) {
      normalized[normalized.length - 1] = { frameIndex: prev.frameIndex, value: pt.value }
    }
    else {
      normalized.push(pt)
    }
  }

  const allEqual = normalized.every(pt => Math.abs(pt.value - normalized[0]!.value) < EPSILON)
  if (allEqual)
    return formatNum(normalized[0]!.value)

  let expr = formatNum(normalized[normalized.length - 1]!.value)
  for (let i = normalized.length - 2; i >= 0; i--) {
    const a = normalized[i]!
    const b = normalized[i + 1]!
    const span = b.frameIndex - a.frameIndex
    let segmentExpr: string
    if (span <= 0 || Math.abs(b.value - a.value) < EPSILON) {
      segmentExpr = formatNum(a.value)
    }
    else {
      const u = `((n-${a.frameIndex})/${span})`
      const delta = b.value - a.value
      segmentExpr = `(${formatNum(a.value)}+(${formatNum(delta)})*${u}*${u}*(3-2*${u}))`
    }
    expr = `if(lt(n,${b.frameIndex}),${segmentExpr},${expr})`
  }
  return expr
}

/**
 * Build ffmpeg per-frame camera expressions (`z`, `x`, `y`) indexed by 0-based
 * frame counter `n` for Lanczos `scale` + `crop`.
 */
export function buildZoompanExpressions(
  keyframes: readonly CameraKeyframe[],
  viewport: ViewportSize,
  scaleFactor: number,
  fps: number,
): ZoompanExpressions {
  const full = fullCameraFrame(viewport)
  const list = keyframes.length > 0
    ? keyframes
    : [
        { tMs: 0, frame: full },
      ]

  const toFrameIndex = (tMs: number) => Math.max(0, Math.round((tMs * fps) / 1000))
  const widthPoints = list.map(k => ({
    frameIndex: toFrameIndex(k.tMs),
    value: k.frame.width * scaleFactor,
  }))
  const xPoints = list.map(k => ({
    frameIndex: toFrameIndex(k.tMs),
    value: k.frame.x * scaleFactor,
  }))
  const yPoints = list.map(k => ({
    frameIndex: toFrameIndex(k.tMs),
    value: k.frame.y * scaleFactor,
  }))

  const sourceWidth = viewport.width * scaleFactor
  const widthExpr = buildPiecewiseScalarExpr(widthPoints)
  const z = widthExpr === formatNum(sourceWidth)
    ? '1'
    : `(${formatNum(sourceWidth)}/${widthExpr})`

  return {
    z,
    x: buildPiecewiseScalarExpr(xPoints),
    y: buildPiecewiseScalarExpr(yPoints),
  }
}

/**
 * Build an ffmpeg concat demuxer manifest mapping timestamped PNG frames onto a
 * continuous timeline of `totalMs` milliseconds.
 */
export function buildConcatManifest(
  frames: readonly CapturedFrame[],
  totalMs: number,
  minFrameDurationSec = 1 / 120,
): string {
  if (frames.length === 0)
    throw new Error('Cannot build concat manifest without captured frames')

  const escapePath = (filePath: string) => filePath.replace(/'/g, '\'\\\'\'')
  const lines: string[] = []
  for (let i = 0; i < frames.length; i++) {
    const current = frames[i]!
    const nextTMs = i + 1 < frames.length
      ? frames[i + 1]!.tMs
      : totalMs
    const durationSec = Math.max(minFrameDurationSec, (nextTMs - current.tMs) / 1000)
    lines.push(`file '${escapePath(current.path)}'`)
    lines.push(`duration ${durationSec.toFixed(6)}`)
  }
  // ffmpeg's concat demuxer requires a trailing file entry so the last frame's
  // duration directive takes effect. The encode command trims to exact totalMs
  // with `-t`.
  const last = frames[frames.length - 1]!
  lines.push(`file '${escapePath(last.path)}'`)
  return `${lines.join('\n')}\n`
}

const LANCZOS_FLAGS = 'lanczos+accurate_rnd+full_chroma_int'

/**
 * Build the ffmpeg filtergraph for 2x RGB Lanczos pan/zoom plus an optional smooth
 * crossfade from the held final frame back to frame 0 for seamless looping.
 *
 * Uses per-frame Lanczos `scale` + `crop` rather than `zoompan`, because ffmpeg's
 * `zoompan` filter hardcodes `SWS_BILINEAR` and blurs UI typography on both 1x
 * downscales and zoomed crops.
 */
export function buildVideoFilterGraph(options: VideoFilterGraphOptions): {
  filterComplex: string
  outputMap: string
  totalOutputSec: number
} {
  const { fps, width, height, durationSec, loopCrossfadeSec, zoompan } = options
  const srcW = options.sourceWidth ?? width
  const srcH = options.sourceHeight ?? height
  const mainDuration = Math.max(0.1, durationSec)
  const crossfade = Math.max(0, loopCrossfadeSec)
  const isStaticCamera = zoompan.z === '1' && zoompan.x === '0' && zoompan.y === '0'
  const cameraFilter = isStaticCamera
    ? `scale=${width}:${height}:flags=${LANCZOS_FLAGS}`
    : [
        `scale=w='max(${width},round(${width}*${zoompan.z}))':h='max(${height},round(${height}*${zoompan.z}))':eval=frame:flags=${LANCZOS_FLAGS}`,
        `crop=w=${width}:h=${height}:x='min(iw-ow,max(0,(${zoompan.x})*(iw/${srcW})))':y='min(ih-oh,max(0,(${zoompan.y})*(ih/${srcH})))'`,
      ].join(',')

  if (crossfade <= 0) {
    return {
      filterComplex: [
        `[0:v]fps=${fps}`,
        'format=gbrp',
        cameraFilter,
        `trim=duration=${mainDuration.toFixed(3)}`,
        'setpts=PTS-STARTPTS',
        `scale=out_color_matrix=bt709:flags=${LANCZOS_FLAGS}`,
        'format=yuv420p[v]',
      ].join(','),
      outputMap: '[v]',
      totalOutputSec: mainDuration,
    }
  }

  const fadeStr = crossfade.toFixed(3)
  const mainStr = mainDuration.toFixed(3)
  const filterComplex = [
    `[0:v]fps=${fps},format=gbrp,${cameraFilter},trim=duration=${mainStr},setpts=PTS-STARTPTS,format=rgb24,tpad=stop_mode=clone:stop_duration=${fadeStr}[main]`,
    `[1:v]format=rgb24,scale=${width}:${height}:flags=${LANCZOS_FLAGS},fps=${fps},trim=duration=${fadeStr},setpts=PTS-STARTPTS[first]`,
    `[main][first]xfade=transition=fade:duration=${fadeStr}:offset=${mainStr},scale=out_color_matrix=bt709:flags=${LANCZOS_FLAGS},format=yuv420p[v]`,
  ].join(';')

  return {
    filterComplex,
    outputMap: '[v]',
    totalOutputSec: mainDuration + crossfade,
  }
}

/**
 * Build the ffmpeg arguments that encode the captured frames into one MP4 of `width` x `height`.
 * The camera expressions state source pixels, so one recording gives an output of any size: the
 * Lanczos `scale` + `crop` chain scales each camera crop to the output size.
 */
export function buildEncodeArgs(options: EncodeOptions): string[] {
  const { filterComplex, outputMap, totalOutputSec } = buildVideoFilterGraph(options)
  const args = [
    '-y',
    '-f',
    'concat',
    '-safe',
    '0',
    '-i',
    options.manifestPath,
  ]
  if (options.loopCrossfadeSec > 0) {
    args.push(
      '-loop',
      '1',
      '-t',
      options.loopCrossfadeSec.toFixed(3),
      '-framerate',
      String(options.fps),
      '-i',
      options.firstFramePath,
    )
  }
  args.push(
    '-filter_complex',
    filterComplex,
    '-map',
    outputMap,
    '-t',
    totalOutputSec.toFixed(3),
    '-c:v',
    'libx264',
    '-preset',
    options.preset,
    '-crf',
    String(options.crf),
    '-x264-params',
    'deblock=-2,-2:aq-mode=2',
    '-pix_fmt',
    'yuv420p',
    '-colorspace',
    'bt709',
    '-color_primaries',
    'bt709',
    '-color_trc',
    'bt709',
    '-movflags',
    '+faststart',
    '-an',
    options.outPath,
  )
  return args
}

async function installDemoCursor(page: Page): Promise<void> {
  await page.evaluate(() => {
    interface DemoCursorWindow extends Window {
      __lmCleanupDemoCursor?: () => void
      __lmPromoteDemoCursor?: () => void
      __lmDemoCursorOrigTopLayer?: {
        showModal?: HTMLDialogElement['showModal']
        showPopover?: HTMLElement['showPopover']
        hidePopover?: HTMLElement['hidePopover']
        togglePopover?: HTMLElement['togglePopover']
      }
    }

    const win = window as unknown as DemoCursorWindow
    win.__lmCleanupDemoCursor?.()

    const existing = document.getElementById('__lm_demo_cursor_root')
    if (existing)
      existing.remove()
    const existingStyle = document.getElementById('__lm_demo_cursor_style')
    if (existingStyle)
      existingStyle.remove()

    const style = document.createElement('style')
    style.id = '__lm_demo_cursor_style'
    style.textContent = `
      #__lm_demo_cursor_root {
        position: fixed;
        inset: 0;
        width: 100%;
        height: 100%;
        margin: 0;
        padding: 0;
        border: 0;
        background: transparent;
        pointer-events: none;
        z-index: 2147483647;
        overflow: hidden;
      }
      #__lm_demo_cursor_root::backdrop {
        display: none;
      }
      #__lm_demo_cursor {
        position: fixed;
        left: 0;
        top: 0;
        width: 33px;
        height: 33px;
        opacity: 0;
        transform: translate3d(-100px, -100px, 0);
        filter: drop-shadow(0 3px 6px rgba(0, 0, 0, 0.38));
        transition: opacity 120ms ease-out;
        will-change: transform;
      }
      .__lm_demo_ripple {
        position: fixed;
        width: 42px;
        height: 42px;
        margin-left: -21px;
        margin-top: -21px;
        border-radius: 9999px;
        border: 3px solid #2563eb;
        background: rgba(37, 99, 235, 0.16);
        transform: scale(0.35);
        opacity: 0.95;
        animation: __lm_demo_ripple_anim 340ms cubic-bezier(0.22, 1, 0.36, 1) forwards;
      }
      .__lm_demo_wheel {
        position: fixed;
        width: 33px;
        height: 33px;
        margin-left: -16.5px;
        margin-top: -16.5px;
        border-radius: 9999px;
        border: 3px solid #0ea5e9;
        background: rgba(14, 165, 233, 0.14);
        transform: scale(0.5);
        opacity: 0.85;
        animation: __lm_demo_ripple_anim 280ms ease-out forwards;
      }
      @keyframes __lm_demo_ripple_anim {
        to {
          transform: scale(1.45);
          opacity: 0;
        }
      }
    `
    document.head.appendChild(style)

    const root = document.createElement('div')
    root.id = '__lm_demo_cursor_root'
    // Use popover="manual" so the demo cursor renders in the CSS Top Layer
    // above modal <dialog> elements (including ::backdrop) and popover menus
    // without dismissing popover="auto" menus or stealing focus.
    root.setAttribute('popover', 'manual')

    const cursor = document.createElement('div')
    cursor.id = '__lm_demo_cursor'
    cursor.innerHTML = `<svg width="33" height="33" viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg">
      <path d="M4.5 3.2L19.2 12.1L12.6 13.7L9.3 19.8L4.5 3.2Z" fill="#0f172a" stroke="#ffffff" stroke-width="1.65" stroke-linejoin="round"/>
    </svg>`
    root.appendChild(cursor)
    document.body.appendChild(root)

    if (!win.__lmDemoCursorOrigTopLayer) {
      const dialogProto = HTMLDialogElement.prototype
      const htmlProto = HTMLElement.prototype
      const orig = {
        showModal: dialogProto.showModal,
        showPopover: htmlProto.showPopover,
        hidePopover: htmlProto.hidePopover,
        togglePopover: htmlProto.togglePopover,
      }
      win.__lmDemoCursorOrigTopLayer = orig

      // CSS Top Layer paints in last-opened-on-top order. Re-promote the cursor
      // overlay whenever another dialog or popover enters the top layer.
      if (typeof orig.showModal === 'function') {
        dialogProto.showModal = function showModalWithDemoCursor(this: HTMLDialogElement) {
          orig.showModal.call(this)
          win.__lmPromoteDemoCursor?.()
        }
      }
      if (typeof orig.showPopover === 'function') {
        htmlProto.showPopover = function showPopoverWithDemoCursor(
          this: HTMLElement,
          ...args: Parameters<HTMLElement['showPopover']>
        ) {
          orig.showPopover.apply(this, args)
          if (this.id !== '__lm_demo_cursor_root')
            win.__lmPromoteDemoCursor?.()
        }
      }
      if (typeof orig.togglePopover === 'function') {
        htmlProto.togglePopover = function togglePopoverWithDemoCursor(
          this: HTMLElement,
          ...args: Parameters<HTMLElement['togglePopover']>
        ) {
          const result = orig.togglePopover.apply(this, args)
          if (this.id !== '__lm_demo_cursor_root' && this.matches(':popover-open'))
            win.__lmPromoteDemoCursor?.()
          return result
        }
      }
    }

    const origTopLayer = win.__lmDemoCursorOrigTopLayer
    const promoteToTopLayer = () => {
      if (!root.isConnected || typeof origTopLayer.showPopover !== 'function')
        return
      try {
        if (root.matches(':popover-open') && typeof origTopLayer.hidePopover === 'function')
          origTopLayer.hidePopover.call(root)
        origTopLayer.showPopover.call(root)
      }
      catch {
        // Ignore if the document is mid-teardown or not fully active.
      }
    }
    win.__lmPromoteDemoCursor = promoteToTopLayer
    promoteToTopLayer()

    let lastX = -100
    let lastY = -100
    const place = (x: number, y: number) => {
      lastX = x
      lastY = y
      cursor.style.opacity = '1'
      cursor.style.transform = `translate3d(${x - 6}px, ${y - 4}px, 0)`
    }
    const pulse = (cls: string, x: number, y: number) => {
      const el = document.createElement('div')
      el.className = cls
      el.style.left = `${x}px`
      el.style.top = `${y}px`
      root.appendChild(el)
      setTimeout(() => el.remove(), 400)
    }

    const onMove = (e: MouseEvent) => place(e.clientX, e.clientY)
    const onDown = (e: MouseEvent) => {
      place(e.clientX, e.clientY)
      pulse('__lm_demo_ripple', e.clientX, e.clientY)
    }
    const onWheel = (e: WheelEvent) => {
      const x = Number.isFinite(e.clientX) && e.clientX > 0
        ? e.clientX
        : lastX
      const y = Number.isFinite(e.clientY) && e.clientY > 0
        ? e.clientY
        : lastY
      if (x >= 0 && y >= 0)
        pulse('__lm_demo_wheel', x, y)
    }
    // Also re-promote on native toggle events (for example declarative popovertarget buttons).
    const onToggle = (e: Event) => {
      if (e.target !== root && (e as ToggleEvent).newState === 'open')
        promoteToTopLayer()
    }

    window.addEventListener('pointermove', onMove, { capture: true, passive: true })
    window.addEventListener('mousemove', onMove, { capture: true, passive: true })
    window.addEventListener('mousedown', onDown, { capture: true, passive: true })
    window.addEventListener('wheel', onWheel, { capture: true, passive: true })
    window.addEventListener('toggle', onToggle, { capture: true, passive: true })

    win.__lmCleanupDemoCursor = () => {
      window.removeEventListener('pointermove', onMove, { capture: true })
      window.removeEventListener('mousemove', onMove, { capture: true })
      window.removeEventListener('mousedown', onDown, { capture: true })
      window.removeEventListener('wheel', onWheel, { capture: true })
      window.removeEventListener('toggle', onToggle, { capture: true })
      if (win.__lmPromoteDemoCursor === promoteToTopLayer)
        delete win.__lmPromoteDemoCursor
    }
  })
}

/**
 * Records a settled Playwright page as 2x Retina lossless PNG frames via CDP
 * `Page.startScreencast`, tracks smooth pan/zoom camera keyframes, and encodes
 * a visually lossless BT.709 H.264 MP4 with zero loading-screen prefix.
 */
export class SiteVideoRecorder {
  private readonly page: Page
  private readonly cdp: CDPSession
  private readonly workDir: string
  private readonly viewport: ViewportSize
  private readonly scaleFactor: number
  private readonly fps: number
  private readonly crf: number
  private readonly preset: string
  private readonly loopCrossfadeMs: number
  private readonly expectedWidth: number
  private readonly expectedHeight: number
  private readonly startPerfMs: number
  private readonly frames: CapturedFrame[] = []
  private readonly keyframes: CameraKeyframe[] = []
  private currentCamera: CameraFrame
  private writeQueue: Promise<void> = Promise.resolve()
  private stopped = false
  private pointerX: number
  private pointerY: number

  private constructor(
    page: Page,
    cdp: CDPSession,
    options: Required<Pick<RecorderOptions, 'workDir' | 'viewport' | 'scaleFactor' | 'fps' | 'crf' | 'preset' | 'loopCrossfadeMs' | 'initialPointer'>>,
    startPerfMs: number,
  ) {
    this.page = page
    this.cdp = cdp
    this.workDir = options.workDir
    this.viewport = options.viewport
    this.scaleFactor = options.scaleFactor
    this.fps = options.fps
    this.crf = options.crf
    this.preset = options.preset
    this.loopCrossfadeMs = options.loopCrossfadeMs
    this.expectedWidth = Math.round(options.viewport.width * options.scaleFactor)
    this.expectedHeight = Math.round(options.viewport.height * options.scaleFactor)
    this.startPerfMs = startPerfMs
    this.currentCamera = fullCameraFrame(options.viewport)
    this.keyframes.push({ tMs: 0, frame: this.currentCamera })
    this.pointerX = options.initialPointer.x
    this.pointerY = options.initialPointer.y
  }

  /**
   * Begin recording AFTER the page has finished loading, hydrating, and settling
   * its theme so frame 0 is guaranteed to have no loading screen.
   */
  static async start(page: Page, options: RecorderOptions): Promise<SiteVideoRecorder> {
    const scaleFactor = options.scaleFactor ?? 2
    const fps = options.fps ?? 30
    const crf = options.crf ?? 12
    const preset = options.preset ?? 'veryslow'
    const loopCrossfadeMs = Math.max(0, options.loopCrossfadeMs ?? 1000)
    const showCursor = options.showCursor ?? true
    const initialPointer = options.initialPointer ?? {
      x: options.viewport.width / 2,
      y: options.viewport.height / 2,
    }

    mkdirSync(options.workDir, { recursive: true })
    if (showCursor)
      await installDemoCursor(page)

    const cdp = await page.context().newCDPSession(page)
    // Capture frame 0 before starting the screencast so the timeline begins at
    // t = 0 with a crisp full-resolution PNG of the settled workspace.
    const initialPng = await page.screenshot({ type: 'png' })
    const startPerfMs = performance.now()

    const recorder = new SiteVideoRecorder(
      page,
      cdp,
      {
        workDir: options.workDir,
        viewport: options.viewport,
        scaleFactor,
        fps,
        crf,
        preset,
        loopCrossfadeMs,
        initialPointer,
      },
      startPerfMs,
    )
    recorder.recordPngSync(initialPng, 0)

    cdp.on('Page.screencastFrame', (event) => {
      if (recorder.stopped) {
        void cdp.send('Page.screencastFrameAck', { sessionId: event.sessionId }).catch(() => {})
        return
      }
      const arrivalMs = recorder.nowMs()
      const buf = Buffer.from(event.data, 'base64')
      recorder.writeQueue = recorder.writeQueue.then(async () => {
        if (!recorder.stopped)
          await recorder.recordPngAsync(buf, arrivalMs)
        await cdp.send('Page.screencastFrameAck', { sessionId: event.sessionId }).catch(() => {})
      })
    })

    await cdp.send('Page.startScreencast', {
      format: 'png',
      maxWidth: recorder.expectedWidth,
      maxHeight: recorder.expectedHeight,
      everyNthFrame: 1,
    })
    return recorder
  }

  /** Elapsed recording time in milliseconds since frame 0. */
  nowMs(): number {
    return Math.max(0, performance.now() - this.startPerfMs)
  }

  /** Wait while keeping recording active. */
  async wait(ms: number): Promise<void> {
    if (ms > 0)
      await this.page.waitForTimeout(ms)
  }

  /** Capture an explicit lossless PNG snapshot at the current timestamp. */
  async captureFrame(): Promise<void> {
    if (this.stopped)
      return
    const png = await this.page.screenshot({ type: 'png' })
    const tMs = this.nowMs()
    this.writeQueue = this.writeQueue.then(() => this.recordPngAsync(png, tMs))
    await this.writeQueue
  }

  /** Smoothly transition camera to focus on a CSS-coordinate rectangle. */
  async zoomToRect(target: Rect, options: ZoomOptions = {}): Promise<void> {
    const { transitionMs, waitMs } = resolveZoomWaitMs(options)
    const nextFrame = computeTargetCameraFrame(this.viewport, target, options)
    this.pushCameraTransition(nextFrame, transitionMs)
    if (waitMs > 0)
      await this.wait(waitMs)
  }

  /** Smoothly transition camera to focus on a visible Playwright locator. */
  async zoomToLocator(locator: Locator, options: ZoomOptions = {}): Promise<void> {
    const box = await locator.boundingBox()
    if (!box || box.width <= 0 || box.height <= 0)
      return
    await this.zoomToRect(box, options)
  }

  /** Smoothly zoom back out to the full 1.0x viewport. */
  async zoomOut(options: Pick<ZoomOptions, 'transitionMs' | 'settleMs' | 'waitForTransition'> = {}): Promise<void> {
    const { transitionMs, waitMs } = resolveZoomWaitMs(options)
    this.pushCameraTransition(fullCameraFrame(this.viewport), transitionMs)
    if (waitMs > 0)
      await this.wait(waitMs)
  }

  /** Move the pointer smoothly from its previous position to `(x, y)`. */
  async movePointer(x: number, y: number, steps = 14, durationMs = DEFAULT_POINTER_GLIDE_MS): Promise<void> {
    const startX = this.pointerX
    const startY = this.pointerY
    const count = Math.max(1, steps)
    const stepDelay = durationMs / count
    for (let i = 1; i <= count; i++) {
      const s = smoothstep(i / count)
      const nx = startX + (x - startX) * s
      const ny = startY + (y - startY) * s
      await this.page.mouse.move(nx, ny)
      this.pointerX = nx
      this.pointerY = ny
      if (stepDelay >= 8)
        await this.wait(Math.round(stepDelay))
    }
  }

  /** Glide pointer smoothly to the center of `locator` and hover it. */
  async hoverLocator(locator: Locator, durationMs = DEFAULT_POINTER_GLIDE_MS): Promise<void> {
    const box = await locator.boundingBox()
    if (!box || box.width <= 0 || box.height <= 0) {
      await locator.hover()
      return
    }
    await this.movePointer(box.x + box.width / 2, box.y + box.height / 2, 14, durationMs)
  }

  /** Glide pointer smoothly to the center of `locator`, pause briefly, and click. */
  async clickLocator(locator: Locator, durationMs = DEFAULT_POINTER_GLIDE_MS): Promise<void> {
    const box = await locator.boundingBox()
    if (!box || box.width <= 0 || box.height <= 0) {
      await locator.click()
      return
    }
    const cx = box.x + box.width / 2
    const cy = box.y + box.height / 2
    await this.movePointer(cx, cy, 14, durationMs)
    await this.wait(DEFAULT_PRE_CLICK_PAUSE_MS)
    await this.page.mouse.click(cx, cy)
  }

  /** Glide pointer to `(fromX, fromY)` and drag smoothly to `(toX, toY)`. */
  async drag(fromX: number, fromY: number, toX: number, toY: number, durationMs = 480): Promise<void> {
    await this.movePointer(fromX, fromY, 12, 260)
    await this.wait(120)
    await this.page.mouse.down()
    await this.movePointer(toX, toY, 20, durationMs)
    await this.wait(120)
    await this.page.mouse.up()
  }

  /**
   * Stop recording, write the concat manifest, apply the camera moves in RGB (`gbrp`), and encode
   * the BT.709 H.264 MP4 at both sizes. Also write frame 0 as the poster.
   */
  async finish(outputs: RecorderOutputs): Promise<void> {
    if (this.stopped)
      throw new Error('SiteVideoRecorder.finish() was already called')

    const finalPng = await this.page.screenshot({ type: 'png' })
    const totalMs = Math.max(100, this.nowMs())
    this.stopped = true

    await this.cdp.send('Page.stopScreencast').catch(() => {})
    await this.writeQueue
    await this.recordPngAsync(finalPng, totalMs)
    await this.cdp.detach().catch(() => {})

    // Hold the final camera state until the end of the clip.
    this.keyframes.push({ tMs: totalMs, frame: this.currentCamera })

    const manifestPath = join(this.workDir, 'concat.txt')
    writeFileSync(manifestPath, buildConcatManifest(this.frames, totalMs), 'utf8')

    const firstFramePath = this.frames[0]!.path
    const shared = {
      manifestPath,
      firstFramePath,
      fps: this.fps,
      sourceWidth: this.expectedWidth,
      sourceHeight: this.expectedHeight,
      durationSec: totalMs / 1000,
      loopCrossfadeSec: this.loopCrossfadeMs / 1000,
      zoompan: buildZoompanExpressions(this.keyframes, this.viewport, this.scaleFactor, this.fps),
      crf: this.crf,
      preset: this.preset,
    }
    const encodes: EncodeOptions[] = [
      {
        ...shared,
        width: this.expectedWidth,
        height: this.expectedHeight,
        outPath: outputs.largeVideo,
      },
      {
        ...shared,
        width: this.viewport.width,
        height: this.viewport.height,
        outPath: outputs.smallVideo,
      },
    ]
    // Both encodes at once. Each one decodes every frame and runs its zoompan filter on one
    // thread, so the two overlap well: on a 10-core machine, the two encodes of one clip took
    // 14.5 s at once and 18.7 s one after the other. allSettled lets a failed encode's partner
    // finish, so no ffmpeg process still writes after this method throws.
    for (const encode of encodes)
      mkdirSync(dirname(encode.outPath), { recursive: true })
    const results = await Promise.allSettled(encodes.map(encode => execFileAsync('ffmpeg', buildEncodeArgs(encode))))
    const failed = results.find((result): result is PromiseRejectedResult => result.status === 'rejected')
    if (failed)
      throw failed.reason

    mkdirSync(dirname(outputs.poster), { recursive: true })
    copyFileSync(firstFramePath, outputs.poster)
  }

  private pushCameraTransition(nextFrame: CameraFrame, transitionMs: number): void {
    const t0 = this.nowMs()
    const last = this.keyframes[this.keyframes.length - 1]
    // Hold the current camera steady until t0 unless a keyframe already lands at or after t0.
    const startMs = last && last.tMs > t0
      ? last.tMs
      : t0
    this.keyframes.push({ tMs: startMs, frame: this.currentCamera })
    this.keyframes.push({ tMs: startMs + transitionMs, frame: nextFrame })
    this.currentCamera = nextFrame
  }

  private isExpectedPngDimensions(png: Buffer): boolean {
    if (png.length < 24)
      return false
    // PNG magic signature + IHDR width/height at offsets 16..23.
    const width = png.readUInt32BE(16)
    const height = png.readUInt32BE(20)
    return width === this.expectedWidth && height === this.expectedHeight
  }

  private nextMonotonicMs(rawMs: number): number {
    const prev = this.frames[this.frames.length - 1]
    if (!prev)
      return Math.max(0, rawMs)
    return Math.max(prev.tMs + 1, rawMs)
  }

  private recordPngSync(png: Buffer, rawMs: number): void {
    if (!this.isExpectedPngDimensions(png)) {
      throw new Error(
        `Unexpected frame dimensions: got ${png.length >= 24
          ? `${png.readUInt32BE(16)}x${png.readUInt32BE(20)}`
          : 'invalid PNG'}, want ${this.expectedWidth}x${this.expectedHeight}`,
      )
    }
    const index = this.frames.length
    const framePath = join(this.workDir, `frame_${String(index).padStart(5, '0')}.png`)
    writeFileSync(framePath, png)
    this.frames.push({
      path: framePath,
      tMs: this.nextMonotonicMs(rawMs),
    })
  }

  private async recordPngAsync(png: Buffer, rawMs: number): Promise<void> {
    if (!this.isExpectedPngDimensions(png))
      return
    const index = this.frames.length
    const framePath = join(this.workDir, `frame_${String(index).padStart(5, '0')}.png`)
    await writeFile(framePath, png)
    this.frames.push({
      path: framePath,
      tMs: this.nextMonotonicMs(rawMs),
    })
  }
}
