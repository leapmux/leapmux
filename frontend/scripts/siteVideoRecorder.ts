import type { CDPSession, Locator, Page } from '@playwright/test'
import type { PointerOverlay, PointerOverlayLayout } from './siteVideoPointer'
import { Buffer } from 'node:buffer'
import { execFile } from 'node:child_process'
import { copyFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { promisify } from 'node:util'
import { DEFAULT_POINTER_GLIDE_MS, finishVideoPointerCapture, installVideoPointerCapture, POINTER_PIXELS_PER_MS, readVideoPointerPosition, samplePointerFrames, setVideoPointerGliding, writePointerOverlay } from './siteVideoPointer'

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
/** Default pause after the pointer lands on a target and before clicking. */
export const DEFAULT_PRE_CLICK_PAUSE_MS = 100
const MIN_POINTER_GLIDE_MS = 120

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
  /** Render the cursor and the click and wheel ripples in the video (default: true). */
  showCursor?: boolean
  /** Starting logical pointer coordinates before the first move (default: viewport center). */
  initialPointer?: { x: number, y: number }
}

interface CapturedFrame {
  path: string
  tMs: number
}

interface VideoWaitCut {
  startMs: number
  endMs: number
}

/** Sort and coalesce overlapping or touching wait cuts into disjoint ascending intervals. */
export function mergeWaitCuts(cuts: readonly VideoWaitCut[]): VideoWaitCut[] {
  const valid = cuts
    .filter(cut => cut.endMs > cut.startMs)
    .sort((left, right) => left.startMs - right.startMs || left.endMs - right.endMs)
  const merged: VideoWaitCut[] = []
  for (const cut of valid) {
    const previous = merged.at(-1)
    if (previous && cut.startMs <= previous.endMs)
      previous.endMs = Math.max(previous.endMs, cut.endMs)
    else
      merged.push({ startMs: cut.startMs, endMs: cut.endMs })
  }
  return merged
}

/** Map capture time to playback time after removing sequential waits. */
export function retimeAfterWaitCuts(tMs: number, cuts: readonly VideoWaitCut[]): number {
  let removedMs = 0
  for (const cut of mergeWaitCuts(cuts)) {
    if (tMs < cut.startMs)
      break
    if (tMs <= cut.endMs)
      return cut.startMs - removedMs
    removedMs += cut.endMs - cut.startMs
  }
  return tMs - removedMs
}

/** At a cut, keep the most recent screen so the next action sees the ready UI. */
export function retimeCapturedFrames(frames: readonly CapturedFrame[], cuts: readonly VideoWaitCut[]): CapturedFrame[] {
  const playback: CapturedFrame[] = []
  for (const frame of frames) {
    const next = {
      path: frame.path,
      tMs: retimeAfterWaitCuts(frame.tMs, cuts),
    }
    if (playback.at(-1)?.tMs === next.tMs)
      playback[playback.length - 1] = next
    else
      playback.push(next)
  }
  return playback
}

export interface ZoompanExpressions {
  z: string
  x: string
  y: string
}

export interface VideoOutputSize {
  /** Output width in pixels. */
  width: number
  /** Output height in pixels. */
  height: number
}

export interface VideoOutputTarget extends VideoOutputSize {
  /** Destination MP4 path. */
  outPath: string
}

export interface EncodeOptions {
  /** The concat manifest of the captured frames. */
  manifestPath: string
  /** Frame 0, which the loop crossfade returns to. */
  firstFramePath: string
  fps: number
  /** The size of the captured source PNG frames in pixels. */
  sourceWidth: number
  sourceHeight: number
  durationSec: number
  loopCrossfadeSec: number
  zoompan: ZoompanExpressions
  pointer?: PointerOverlay
  crf: number
  preset: string
  /** One or more output MP4 files encoded in a single ffmpeg invocation. */
  outputs: readonly VideoOutputTarget[]
}

export interface VideoFilterGraphOptions {
  fps: number
  /** The size of the captured source PNG frames in pixels. */
  sourceWidth: number
  sourceHeight: number
  /** One or more output sizes produced from the shared decoded source stream. */
  outputs: readonly VideoOutputSize[]
  durationSec: number
  loopCrossfadeSec: number
  zoompan: ZoompanExpressions
  pointer?: PointerOverlayLayout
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

function pointerFilters(fps: number, pointer?: PointerOverlayLayout): string {
  const screen = `[0:v]fps=${fps}`
  if (!pointer)
    return screen

  const { layers, spriteSize } = pointer
  const filters = [`${screen}[screen0]`]
  if (layers.length > 1) {
    const outputs = layers.map((_, layer) => `[strip${layer}]`).join('')
    filters.push(`[1:v]split=${layers.length}${outputs}`)
  }
  for (const [layer, position] of layers.entries()) {
    const input = layers.length === 1
      ? '[1:v]'
      : `[strip${layer}]`
    const nextScreen = layer + 1 === layers.length
      ? ''
      : `[screen${layer + 1}]`
    filters.push(`${input}crop=${spriteSize}:${spriteSize}:0:${layer * spriteSize}[sprite${layer}]`)
    filters.push(`[screen${layer}][sprite${layer}]overlay=x='${position.x}':y='${position.y}':eval=frame:format=rgb${nextScreen}`)
  }
  return filters.join(';')
}

/**
 * Build the ffmpeg filtergraph for 2x RGB Lanczos pan/zoom plus an optional smooth
 * crossfade from the held final frame back to frame 0 for seamless looping.
 *
 * When multiple output sizes are requested (2x and 1x), splits once after
 * `pointerFilters` and `format=gbrp` so lossless PNG decoding and cursor overlay
 * compositing run once while each output scales directly from the 2x source in a
 * single Lanczos pass.
 *
 * Uses per-frame Lanczos `scale` + `crop` rather than `zoompan`, because ffmpeg's
 * `zoompan` filter hardcodes `SWS_BILINEAR` and blurs UI typography on both 1x
 * downscales and zoomed crops.
 */
export function buildVideoFilterGraph(options: VideoFilterGraphOptions): {
  filterComplex: string
  outputMaps: string[]
  totalOutputSec: number
} {
  const { fps, sourceWidth, sourceHeight, outputs, durationSec, loopCrossfadeSec, zoompan, pointer } = options
  if (outputs.length === 0)
    throw new Error('Cannot build video filter graph without outputs')

  const mainDuration = Math.max(0.1, durationSec)
  const crossfade = Math.max(0, loopCrossfadeSec)
  const mainStr = mainDuration.toFixed(3)
  const fadeStr = crossfade.toFixed(3)
  const screen = pointerFilters(fps, pointer)
  const isStaticCamera = zoompan.z === '1' && zoompan.x === '0' && zoompan.y === '0'
  const cameraFilters = (width: number, height: number): string[] => {
    if (isStaticCamera) {
      return width === sourceWidth && height === sourceHeight
        ? []
        : [`scale=${width}:${height}:flags=${LANCZOS_FLAGS}`]
    }
    return [
      `scale=w='max(${width},round(${width}*${zoompan.z}))':h='max(${height},round(${height}*${zoompan.z}))':eval=frame:flags=${LANCZOS_FLAGS}`,
      `crop=w=${width}:h=${height}:x='min(iw-ow,max(0,(${zoompan.x})*(iw/${sourceWidth})))':y='min(ih-oh,max(0,(${zoompan.y})*(ih/${sourceHeight})))'`,
    ]
  }
  const outputMaps = outputs.map((_, index) => `[v${index}]`)
  const firstInput = `[${pointer ? 2 : 1}:v]`

  if (outputs.length === 1) {
    const { width, height } = outputs[0]!
    const cam = cameraFilters(width, height)
    if (crossfade <= 0) {
      return {
        filterComplex: [
          screen,
          'format=gbrp',
          ...cam,
          `trim=duration=${mainStr}`,
          'setpts=PTS-STARTPTS',
          `scale=out_color_matrix=bt709:flags=${LANCZOS_FLAGS}`,
          'format=yuv420p[v0]',
        ].join(','),
        outputMaps,
        totalOutputSec: mainDuration,
      }
    }
    const firstScale = width === sourceWidth && height === sourceHeight
      ? []
      : [`scale=${width}:${height}:flags=${LANCZOS_FLAGS}`]
    return {
      filterComplex: [
        [
          screen,
          'format=gbrp',
          ...cam,
          `trim=duration=${mainStr}`,
          'setpts=PTS-STARTPTS',
          'format=rgb24',
          `tpad=stop_mode=clone:stop_duration=${fadeStr}[main0]`,
        ].join(','),
        [
          `${firstInput}format=rgb24`,
          ...firstScale,
          `fps=${fps}`,
          `trim=duration=${fadeStr}`,
          'setpts=PTS-STARTPTS[first0]',
        ].join(','),
        `[main0][first0]xfade=transition=fade:duration=${fadeStr}:offset=${mainStr},scale=out_color_matrix=bt709:flags=${LANCZOS_FLAGS},format=yuv420p[v0]`,
      ].join(';'),
      outputMaps,
      totalOutputSec: mainDuration + crossfade,
    }
  }

  const srcPads = outputs.map((_, index) => `[src${index}]`).join('')
  const chains: string[] = [
    `${screen},format=gbrp,split=${outputs.length}${srcPads}`,
  ]

  if (crossfade <= 0) {
    for (const [index, output] of outputs.entries()) {
      const branchFilters = [
        ...cameraFilters(output.width, output.height),
        `trim=duration=${mainStr}`,
        'setpts=PTS-STARTPTS',
        `scale=out_color_matrix=bt709:flags=${LANCZOS_FLAGS}`,
        `format=yuv420p[v${index}]`,
      ]
      chains.push(`[src${index}]${branchFilters.join(',')}`)
    }
    return {
      filterComplex: chains.join(';'),
      outputMaps,
      totalOutputSec: mainDuration,
    }
  }

  const firstPads = outputs.map((_, index) => `[firstSrc${index}]`).join('')
  chains.push(
    `${firstInput}format=rgb24,fps=${fps},trim=duration=${fadeStr},setpts=PTS-STARTPTS,split=${outputs.length}${firstPads}`,
  )
  for (const [index, output] of outputs.entries()) {
    const mainFilters = [
      ...cameraFilters(output.width, output.height),
      `trim=duration=${mainStr}`,
      'setpts=PTS-STARTPTS',
      'format=rgb24',
      `tpad=stop_mode=clone:stop_duration=${fadeStr}[main${index}]`,
    ]
    chains.push(`[src${index}]${mainFilters.join(',')}`)
    let firstPad = `[firstSrc${index}]`
    if (output.width !== sourceWidth || output.height !== sourceHeight) {
      chains.push(`[firstSrc${index}]scale=${output.width}:${output.height}:flags=${LANCZOS_FLAGS}[first${index}]`)
      firstPad = `[first${index}]`
    }
    chains.push(
      `[main${index}]${firstPad}xfade=transition=fade:duration=${fadeStr}:offset=${mainStr},scale=out_color_matrix=bt709:flags=${LANCZOS_FLAGS},format=yuv420p[v${index}]`,
    )
  }

  return {
    filterComplex: chains.join(';'),
    outputMaps,
    totalOutputSec: mainDuration + crossfade,
  }
}

/**
 * Build the ffmpeg arguments that encode the captured frames into one or more MP4 outputs in a
 * single ffmpeg invocation. The camera expressions state source pixels, so one decoded stream
 * produces every output size via its own Lanczos `scale` + `crop` branch.
 */
export function buildEncodeArgs(options: EncodeOptions): string[] {
  const { filterComplex, outputMaps, totalOutputSec } = buildVideoFilterGraph(options)
  const args = [
    '-y',
    '-f',
    'concat',
    '-safe',
    '0',
    '-i',
    options.manifestPath,
  ]
  if (options.pointer)
    args.push(...pointerInputArgs(options.pointer, options.fps))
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
  )
  const durationStr = totalOutputSec.toFixed(3)
  for (const [index, output] of options.outputs.entries()) {
    args.push(
      '-map',
      outputMaps[index]!,
      '-t',
      durationStr,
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
      output.outPath,
    )
  }
  return args
}

function pointerInputArgs(pointer: PointerOverlay, fps: number): string[] {
  return [
    '-framerate',
    String(fps),
    '-start_number',
    '0',
    '-i',
    pointer.sequencePath,
  ]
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
  private readonly showCursor: boolean
  private readonly expectedWidth: number
  private readonly expectedHeight: number
  private readonly startPerfMs: number
  private readonly frames: CapturedFrame[] = []
  private readonly keyframes: CameraKeyframe[] = []
  private waitCuts: VideoWaitCut[] = []
  private readonly initialPointer: { x: number, y: number }
  private currentCamera: CameraFrame
  private writeQueue: Promise<void> = Promise.resolve()
  private writeError: unknown = undefined
  private stopped = false
  private pointerX: number
  private pointerY: number

  private constructor(
    page: Page,
    cdp: CDPSession,
    options: Required<Pick<RecorderOptions, 'workDir' | 'viewport' | 'scaleFactor' | 'fps' | 'crf' | 'preset' | 'loopCrossfadeMs' | 'showCursor' | 'initialPointer'>>,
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
    this.showCursor = options.showCursor
    this.expectedWidth = Math.round(options.viewport.width * options.scaleFactor)
    this.expectedHeight = Math.round(options.viewport.height * options.scaleFactor)
    this.startPerfMs = startPerfMs
    this.currentCamera = fullCameraFrame(options.viewport)
    this.keyframes.push({ tMs: 0, frame: this.currentCamera })
    this.initialPointer = options.initialPointer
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
    if (showCursor) {
      await page.mouse.move(initialPointer.x, initialPointer.y)
      await installVideoPointerCapture(page, initialPointer)
    }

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
        showCursor,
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
        try {
          if (!recorder.stopped)
            await recorder.recordPngAsync(buf, arrivalMs)
        }
        catch (error) {
          recorder.writeError ??= error
        }
        finally {
          await cdp.send('Page.screencastFrameAck', { sessionId: event.sessionId }).catch(() => {})
        }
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

  /** Keep the beginning and end of a passive wait in the clip. */
  async shortenWait<T>(keepMs: number, waitForReady: () => Promise<T>): Promise<T> {
    const startMs = this.nowMs()
    const result = await waitForReady()
    const endMs = this.nowMs()
    const boundedKeepMs = Math.max(0, keepMs)
    if (endMs - startMs > boundedKeepMs) {
      this.waitCuts = mergeWaitCuts([
        ...this.waitCuts,
        { startMs: startMs + boundedKeepMs / 2, endMs: endMs - boundedKeepMs / 2 },
      ])
    }
    return result
  }

  /** Capture an explicit lossless PNG snapshot at the current timestamp. */
  async captureFrame(): Promise<void> {
    if (this.stopped)
      return
    const png = await this.page.screenshot({ type: 'png' })
    const tMs = this.nowMs()
    const run = this.writeQueue.then(() => this.recordPngAsync(png, tMs))
    this.writeQueue = run.catch((error) => {
      this.writeError ??= error
    })
    await run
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
    const distance = Math.hypot(x - startX, y - startY)
    if (distance === 0)
      return
    const count = Math.max(1, steps)
    const stepDelay = Math.max(MIN_POINTER_GLIDE_MS, durationMs, distance / POINTER_PIXELS_PER_MS) / count
    if (this.showCursor)
      await setVideoPointerGliding(this.page, true)
    try {
      for (let i = 1; i <= count; i++) {
        await this.wait(stepDelay)
        const s = smoothstep(i / count)
        const nx = startX + (x - startX) * s
        const ny = startY + (y - startY) * s
        await this.page.mouse.move(nx, ny)
        this.pointerX = nx
        this.pointerY = ny
      }
    }
    finally {
      if (this.showCursor)
        await setVideoPointerGliding(this.page, false)
    }
  }

  /** Glide pointer smoothly to the center of `locator` and hover it. */
  async hoverLocator(locator: Locator, durationMs = DEFAULT_POINTER_GLIDE_MS): Promise<void> {
    // A Playwright trial click dispatches pointer input before it suppresses
    // the click. Scroll without moving the pointer so the glide starts here.
    await this.shortenWait(650, () => locator.scrollIntoViewIfNeeded())
    const box = await locator.boundingBox()
    if (!box || box.width <= 0 || box.height <= 0)
      throw new Error(`Cannot glide to a locator with no visible box: ${locator}`)
    await this.movePointer(box.x + box.width / 2, box.y + box.height / 2, 14, durationMs)
  }

  /** Wait for the target to settle, glide to it, then click. */
  async clickLocator(locator: Locator, durationMs = DEFAULT_POINTER_GLIDE_MS): Promise<void> {
    await this.hoverLocator(locator, durationMs)
    await this.wait(DEFAULT_PRE_CLICK_PAUSE_MS)
    await locator.click()
    // A popup can replace its item during the glide. Playwright clicks the
    // current item, so the next glide must start at the actual click position.
    const point = this.showCursor
      ? await readVideoPointerPosition(this.page)
      : undefined
    if (point && point.x >= 0 && point.y >= 0) {
      this.pointerX = point.x
      this.pointerY = point.y
    }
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

    // The two sides of the loop blend share a cursor position.
    if (this.showCursor && this.loopCrossfadeMs > 0 && (this.pointerX !== this.initialPointer.x || this.pointerY !== this.initialPointer.y)) {
      await this.movePointer(this.initialPointer.x, this.initialPointer.y)
      await this.wait(100)
    }
    const finalPng = await this.page.screenshot({ type: 'png' })
    const captureMs = Math.max(100, this.nowMs())
    this.stopped = true

    await this.cdp.send('Page.stopScreencast').catch(() => {})
    await this.writeQueue
    if (this.writeError !== undefined) {
      await this.cdp.detach().catch(() => {})
      throw this.writeError
    }
    await this.recordPngAsync(finalPng, captureMs)
    await this.cdp.detach().catch(() => {})

    // Hold the final camera state until the end of the clip.
    this.keyframes.push({ tMs: captureMs, frame: this.currentCamera })
    const playbackTime = (tMs: number) => retimeAfterWaitCuts(tMs, this.waitCuts)
    const totalMs = playbackTime(captureMs)
    const screenFrames = retimeCapturedFrames(this.frames, this.waitCuts)
    const cameraFrames = this.keyframes.map(keyframe => ({
      ...keyframe,
      tMs: playbackTime(keyframe.tMs),
    }))

    const manifestPath = join(this.workDir, 'concat.txt')
    writeFileSync(manifestPath, buildConcatManifest(screenFrames, totalMs), 'utf8')

    const firstScreenFrame = screenFrames[0]!.path
    const events = this.showCursor
      ? await finishVideoPointerCapture(this.page)
      : []
    let pointer: PointerOverlay | undefined
    if (events.length > 0) {
      const startedAt = performance.timeOrigin + this.startPerfMs
      const recordedEvents = events.map(event => ({
        ...event,
        tMs: playbackTime(event.tMs - startedAt),
      }))
      const frames = samplePointerFrames(recordedEvents, totalMs, this.fps)
      pointer = writePointerOverlay(this.workDir, frames, this.scaleFactor)
    }
    let firstFramePath = firstScreenFrame
    if (pointer) {
      firstFramePath = join(this.workDir, 'poster.png')
      await execFileAsync('ffmpeg', [
        '-y',
        '-i',
        firstScreenFrame,
        ...pointerInputArgs(pointer, this.fps),
        '-filter_complex',
        `${pointerFilters(this.fps, pointer)}[poster]`,
        '-map',
        '[poster]',
        '-frames:v',
        '1',
        '-update',
        '1',
        firstFramePath,
      ], { cwd: this.workDir })
    }
    const encodeTargets: VideoOutputTarget[] = [
      {
        width: this.expectedWidth,
        height: this.expectedHeight,
        outPath: outputs.largeVideo,
      },
      {
        width: this.viewport.width,
        height: this.viewport.height,
        outPath: outputs.smallVideo,
      },
    ]
    for (const target of encodeTargets)
      mkdirSync(dirname(target.outPath), { recursive: true })
    // Encode both 2x and 1x outputs in one multi-output ffmpeg invocation so
    // lossless 2x PNG decoding and pointer overlay compositing run once.
    await execFileAsync('ffmpeg', buildEncodeArgs({
      manifestPath,
      firstFramePath,
      fps: this.fps,
      sourceWidth: this.expectedWidth,
      sourceHeight: this.expectedHeight,
      durationSec: totalMs / 1000,
      loopCrossfadeSec: this.loopCrossfadeMs / 1000,
      zoompan: buildZoompanExpressions(cameraFrames, this.viewport, this.scaleFactor, this.fps),
      ...(pointer
        ? { pointer }
        : {}),
      crf: this.crf,
      preset: this.preset,
      outputs: encodeTargets,
    }), { cwd: this.workDir })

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
