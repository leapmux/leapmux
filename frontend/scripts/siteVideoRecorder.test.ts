import type { Locator } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  buildConcatManifest,
  buildEncodeArgs,
  buildVideoFilterGraph,
  buildZoompanExpressions,
  ClipSmoothnessError,
  computeTargetCameraFrame,
  DEFAULT_CAPTURE_SLOWDOWN,
  DEFAULT_ZOOM_SETTLE_MS,
  DEFAULT_ZOOM_TRANSITION_MS,
  evaluateCameraAt,
  fullCameraFrame,
  measureClipSmoothness,
  mergeWaitCuts,
  resolveCaptureSlowdown,
  resolveScreencastTimestampMs,
  resolveZoomWaitMs,
  retimeAfterWaitCuts,
  retimeCapturedFrames,
  SiteVideoRecorder,
} from './siteVideoRecorder'

const VIEWPORT = { width: 1280, height: 800 }

describe('SiteVideoRecorder clickLocator', () => {
  it('scrolls before the glide and sends the click after the cursor arrives', async () => {
    const calls: string[] = []
    const locator = {
      scrollIntoViewIfNeeded: async () => { calls.push('scroll') },
      boundingBox: async () => ({
        x: 700,
        y: 100,
        width: 80,
        height: 40,
      }),
      click: async (options?: { trial?: boolean }) => { calls.push(options?.trial ? 'trial' : 'click') },
    } as Locator
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), {
      shortenWait: async (_keepMs: number, waitForReady: () => Promise<void>) => waitForReady(),
      movePointer: async (x: number, y: number) => { calls.push(`glide ${x},${y}`) },
      wait: async () => { calls.push('pause') },
    })

    await recorder.clickLocator(locator)

    expect(calls).toEqual([
      'scroll',
      'glide 740,120',
      'pause',
      'click',
    ])
  })
})

describe('SiteVideoRecorder start', () => {
  /** Start a recorder on a fake page, and return the calls that reached the page in their order. */
  async function callsOfStart(captureSlowdown: number): Promise<string[]> {
    const calls: string[] = []
    const png = Buffer.alloc(32)
    png.writeUInt32BE(2560, 16)
    png.writeUInt32BE(1600, 20)
    const page = {
      context: () => ({
        newCDPSession: async () => ({
          on: () => {},
          send: async (method: string) => { calls.push(method) },
        }),
      }),
      evaluate: async () => { calls.push('transitions end') },
      screenshot: async () => {
        calls.push('screenshot')
        return png
      },
      mouse: { move: async () => {} },
    }
    const tmpRoot = resolve(fileURLToPath(new URL('../../.tmp', import.meta.url)))
    mkdirSync(tmpRoot, { recursive: true })
    const workDir = mkdtempSync(join(tmpRoot, 'recorder-test-'))
    try {
      await SiteVideoRecorder.start(page as never, { workDir, viewport: VIEWPORT, showCursor: false, captureSlowdown })
      return calls
    }
    finally {
      rmSync(workDir, { recursive: true, force: true })
    }
  }

  // Chromium leaves a transition at its first frame when the rate changes while it runs.
  it('lets the running transitions end before it slows the page', async () => {
    expect((await callsOfStart(4)).slice(0, 4)).toEqual([
      'transitions end',
      'Animation.enable',
      'Animation.setPlaybackRate',
      'screenshot',
    ])
  })

  it('waits for no transition when it does not slow the page', async () => {
    expect((await callsOfStart(1))[0]).toBe('screenshot')
  })
})

describe('retimeAfterWaitCuts', () => {
  it('shortens passive waits and preserves the timing of later input', () => {
    const cuts = [
      { startMs: 500, endMs: 4500 },
      { startMs: 5500, endMs: 6500 },
    ]
    const captureTimes = [
      -50,
      0,
      500,
      3000,
      4500,
      5000,
      5500,
      6500,
      6750,
      8000,
    ]
    expect(captureTimes.map(tMs => retimeAfterWaitCuts(tMs, cuts))).toEqual([
      -50,
      0,
      500,
      500,
      500,
      1000,
      1500,
      1500,
      1750,
      3000,
    ])
  })

  it('merges overlapping and out-of-order cuts without double-subtracting their overlap', () => {
    // Nested shortenWait pushes the inner cut [400, 1800] before the outer cut [200, 2600].
    const nested = [
      { startMs: 400, endMs: 1800 },
      { startMs: 200, endMs: 2600 },
    ]
    expect(retimeAfterWaitCuts(100, nested)).toBe(100)
    expect(retimeAfterWaitCuts(1000, nested)).toBe(200)
    expect(retimeAfterWaitCuts(3000, nested)).toBe(600)

    const partialOverlap = [
      { startMs: 1000, endMs: 2500 },
      { startMs: 500, endMs: 1500 },
    ]
    expect(retimeAfterWaitCuts(3000, partialOverlap)).toBe(1000)
  })
})

describe('SiteVideoRecorder nested shortenWait and writeQueue error isolation', () => {
  it('merges nested shortenWait intervals so waitCuts stay sorted and disjoint', async () => {
    let clock = 0
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), {
      nowMs: () => clock,
      waitCuts: [],
      captureSlowdown: 1,
    })

    await recorder.shortenWait(400, async () => {
      clock = 500
      await recorder.shortenWait(200, async () => {
        clock = 1500
      })
      clock = 2400
    })

    const waitCuts = (recorder as unknown as { waitCuts: Array<{ startMs: number, endMs: number }> }).waitCuts
    // Outer cut is [200, 2200], inner cut is [600, 1400]: merged must be a single [200, 2200] cut.
    expect(waitCuts).toEqual([
      { startMs: 200, endMs: 2200 },
    ])
    expect(retimeAfterWaitCuts(3000, waitCuts)).toBe(1000)
  })

  it('continues ACKing screencast frames after a write failure and surfaces the error on finish', async () => {
    const acked: number[] = []
    let frameHandler: ((event: { sessionId: number, data: string }) => void) | undefined
    const cdp = {
      on: (event: string, handler: (payload: { sessionId: number, data: string }) => void) => {
        if (event === 'Page.screencastFrame')
          frameHandler = handler
      },
      send: async (method: string, params?: { sessionId?: number }) => {
        if (method === 'Page.screencastFrameAck' && params?.sessionId !== undefined)
          acked.push(params.sessionId)
      },
      detach: async () => {},
    }
    const validPng = Buffer.alloc(32)
    validPng.writeUInt32BE(2560, 16)
    validPng.writeUInt32BE(1600, 20)
    const page = {
      context: () => ({
        newCDPSession: async () => cdp,
      }),
      evaluate: async () => {},
      screenshot: async () => validPng,
      mouse: {
        move: async () => {},
      },
    }
    const tmpRoot = resolve(fileURLToPath(new URL('../../.tmp', import.meta.url)))
    mkdirSync(tmpRoot, { recursive: true })
    const workDir = mkdtempSync(join(tmpRoot, 'recorder-test-'))
    try {
      const recorder = await SiteVideoRecorder.start(page as never, {
        workDir,
        viewport: VIEWPORT,
        scaleFactor: 2,
        showCursor: false,
        loopCrossfadeMs: 0,
      })

      let writes = 0
      ;(recorder as unknown as { recordPngAsync: () => Promise<void> }).recordPngAsync = async () => {
        writes++
        if (writes === 1)
          throw new Error('disk full')
      }

      frameHandler!({
        sessionId: 1,
        data: validPng.toString('base64'),
      })
      frameHandler!({
        sessionId: 2,
        data: validPng.toString('base64'),
      })
      frameHandler!({
        sessionId: 3,
        data: validPng.toString('base64'),
      })

      await expect(recorder.finish({
        largeVideo: join(workDir, 'large.mp4'),
        smallVideo: join(workDir, 'small.mp4'),
        poster: join(workDir, 'poster.png'),
      })).rejects.toThrow('disk full')

      expect(acked).toEqual([1, 2, 3])
      expect(mergeWaitCuts([
        { startMs: 400, endMs: 400 },
        { startMs: 500, endMs: 900 },
        { startMs: 200, endMs: 500 },
      ])).toEqual([
        { startMs: 200, endMs: 900 },
      ])
    }
    finally {
      rmSync(workDir, { recursive: true, force: true })
    }
  })
})

describe('retimeCapturedFrames', () => {
  it('exports the latest screen at the cut and holds the final screen at its new time', () => {
    const frames = [
      { path: 'initial.png', tMs: 0 },
      { path: 'waiting.png', tMs: 700 },
      { path: 'ready.png', tMs: 4200 },
      { path: 'clicked.png', tMs: 6000 },
    ]
    expect(retimeCapturedFrames(frames, [
      { startMs: 500, endMs: 4500 },
    ])).toEqual([
      { path: 'initial.png', tMs: 0 },
      { path: 'ready.png', tMs: 500 },
      { path: 'clicked.png', tMs: 2000 },
    ])
    expect(retimeCapturedFrames(frames, [])).toEqual(frames)
  })
})

describe('computeTargetCameraFrame', () => {
  it('centers on an interior target and preserves exact aspect ratio', () => {
    const frame = computeTargetCameraFrame(
      VIEWPORT,
      {
        x: 540,
        y: 300,
        width: 200,
        height: 120,
      },
      { padding: 40, maxZoom: 2.0 },
    )
    expect(frame.width / frame.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 6)
    // Fit zoom is min(1280/280, 800/200) = 4.0, capped to maxZoom 2.0.
    expect(frame.width).toBeCloseTo(640, 4)
    expect(frame.height).toBeCloseTo(400, 4)
    expect(frame.x).toBeCloseTo(640 - 320, 4)
    expect(frame.y).toBeCloseTo(360 - 200, 4)
  })

  it('clamps corner targets inside the viewport without distorting aspect ratio', () => {
    const topLeft = computeTargetCameraFrame(
      VIEWPORT,
      { x: 10, y: 8, width: 120, height: 40 },
      { padding: 32, maxZoom: 1.8 },
    )
    expect(topLeft.x).toBe(0)
    expect(topLeft.y).toBe(0)
    expect(topLeft.width / topLeft.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 6)

    const bottomRight = computeTargetCameraFrame(
      VIEWPORT,
      {
        x: 1180,
        y: 740,
        width: 90,
        height: 50,
      },
      { padding: 32, maxZoom: 1.8 },
    )
    expect(bottomRight.x + bottomRight.width).toBeCloseTo(VIEWPORT.width, 4)
    expect(bottomRight.y + bottomRight.height).toBeCloseTo(VIEWPORT.height, 4)
    expect(bottomRight.width / bottomRight.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 6)
  })

  it('falls back to full viewport when the target exceeds viewport dimensions', () => {
    const frame = computeTargetCameraFrame(
      VIEWPORT,
      { x: 0, y: 0, width: 1400, height: 900 },
      { padding: 40, maxZoom: 2.0 },
    )
    expect(frame).toEqual(fullCameraFrame(VIEWPORT))
  })
})

describe('evaluateCameraAt', () => {
  it('interpolates smoothly between keyframes while keeping every frame inside the viewport', () => {
    const full = fullCameraFrame(VIEWPORT)
    const zoomed = computeTargetCameraFrame(
      VIEWPORT,
      {
        x: 960,
        y: 60,
        width: 220,
        height: 180,
      },
      { padding: 48, maxZoom: 1.8 },
    )
    const keyframes = [
      { tMs: 0, frame: full },
      { tMs: 500, frame: full },
      { tMs: 1000, frame: zoomed },
      { tMs: 1500, frame: zoomed },
    ]

    expect(evaluateCameraAt(keyframes, VIEWPORT, -100)).toEqual(full)
    expect(evaluateCameraAt(keyframes, VIEWPORT, 250)).toEqual(full)
    expect(evaluateCameraAt(keyframes, VIEWPORT, 1200)).toEqual(zoomed)
    expect(evaluateCameraAt(keyframes, VIEWPORT, 3000)).toEqual(zoomed)

    // Smoothstep at midpoint u = 0.5 evaluates to exactly 0.5.
    const mid = evaluateCameraAt(keyframes, VIEWPORT, 750)
    expect(mid.x).toBeCloseTo((full.x + zoomed.x) / 2, 5)
    expect(mid.y).toBeCloseTo((full.y + zoomed.y) / 2, 5)
    expect(mid.width).toBeCloseTo((full.width + zoomed.width) / 2, 5)
    expect(mid.height).toBeCloseTo((full.height + zoomed.height) / 2, 5)

    for (let t = 500; t <= 1000; t += 25) {
      const f = evaluateCameraAt(keyframes, VIEWPORT, t)
      expect(f.x).toBeGreaterThanOrEqual(-1e-6)
      expect(f.y).toBeGreaterThanOrEqual(-1e-6)
      expect(f.x + f.width).toBeLessThanOrEqual(VIEWPORT.width + 1e-6)
      expect(f.y + f.height).toBeLessThanOrEqual(VIEWPORT.height + 1e-6)
      expect(f.width / f.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 5)
    }
  })
})

describe('buildZoompanExpressions', () => {
  it('emits constant identity expressions when the camera stays static at 1x', () => {
    const full = fullCameraFrame(VIEWPORT)
    const exprs = buildZoompanExpressions(
      [
        { tMs: 0, frame: full },
        { tMs: 3000, frame: full },
      ],
      VIEWPORT,
      2,
      30,
    )
    expect(exprs).toEqual({ z: '1', x: '0', y: '0' })
  })

  it('emits piecewise smoothstep expressions scaled by deviceScaleFactor', () => {
    const full = fullCameraFrame(VIEWPORT)
    const zoomed = {
      x: 320,
      y: 200,
      width: 640,
      height: 400,
    }
    const exprs = buildZoompanExpressions(
      [
        { tMs: 0, frame: full },
        { tMs: 500, frame: full },
        { tMs: 1000, frame: zoomed },
        { tMs: 2000, frame: zoomed },
      ],
      VIEWPORT,
      2,
      30,
    )
    expect(exprs.z).toContain('2560/')
    expect(exprs.z).toContain('if(lt(n,15),2560,if(lt(n,30),')
    expect(exprs.x).toContain('if(lt(n,15),0,if(lt(n,30),')
    expect(exprs.x).toContain('640')
    expect(exprs.y).toContain('400')
  })
})

describe('buildConcatManifest', () => {
  it('writes monotonic frame durations and escapes single quotes in paths', () => {
    const manifest = buildConcatManifest(
      [
        { path: '/tmp/a\'b/frame_00000.png', tMs: 0 },
        { path: '/tmp/a\'b/frame_00001.png', tMs: 400 },
        { path: '/tmp/a\'b/frame_00002.png', tMs: 1200 },
      ],
      1800,
    )
    expect(manifest).toBe([
      'file \'/tmp/a\'\\\'\'b/frame_00000.png\'',
      'duration 0.400000',
      'file \'/tmp/a\'\\\'\'b/frame_00001.png\'',
      'duration 0.800000',
      'file \'/tmp/a\'\\\'\'b/frame_00002.png\'',
      'duration 0.600000',
      'file \'/tmp/a\'\\\'\'b/frame_00002.png\'',
      '',
    ].join('\n'))
  })

  it('preserves exact cumulative timeline without drift across dense retimed frames', () => {
    // 180 frames at 60Hz captured at 3x slowdown -> 5.5556ms spacing (< 1/120s minDuration),
    // followed by a held final frame starting at t = 1500ms through totalMs = 2500ms.
    const frames = [
      { path: '/work/f0.png', tMs: 0 },
      ...Array.from({ length: 180 }, (_, index) => ({
        path: `/work/burst_${index}.png`,
        tMs: 500 + (index * 1000) / 180,
      })),
      { path: '/work/settled.png', tMs: 1500 },
    ]
    const manifest = buildConcatManifest(frames, 2500)
    const lines = manifest.trim().split('\n')
    let cumulativeSec = 0
    let settledStartSec: number | undefined
    for (let i = 0; i < lines.length - 1; i += 2) {
      const fileLine = lines[i]!
      const durLine = lines[i + 1]!
      if (fileLine.includes('settled.png'))
        settledStartSec = cumulativeSec
      const duration = Number.parseFloat(durLine.replace('duration ', ''))
      expect(duration).toBeGreaterThanOrEqual(1 / 120 - 1e-6)
      cumulativeSec += duration
    }
    // Cumulative duration must match totalMs (2.5s) and settled.png must land at 1.5s, not ~2.0s.
    expect(settledStartSec).toBeCloseTo(1.5, 4)
    expect(cumulativeSec).toBeCloseTo(2.5, 5)
  })

  it('keeps the superseding settled frame when an earlier frame lasts less than minFrameDurationSec', () => {
    const manifest = buildConcatManifest(
      [
        { path: '/work/f0.png', tMs: 0 },
        { path: '/work/transient.png', tMs: 1000 },
        { path: '/work/ready.png', tMs: 1001 },
        { path: '/work/end.png', tMs: 2000 },
      ],
      2500,
    )
    expect(manifest).not.toContain('transient.png')
    expect(manifest).toContain('ready.png')
    const durations = manifest
      .split('\n')
      .filter(line => line.startsWith('duration '))
      .map(line => Number.parseFloat(line.slice('duration '.length)))
    expect(durations.reduce((sum, d) => sum + d, 0)).toBeCloseTo(2.5, 5)
  })

  it('absorbs frame 0 minimum-duration clamping on subsequent frames without drifting', () => {
    const manifest = buildConcatManifest(
      [
        { path: '/work/f0.png', tMs: 0 },
        { path: '/work/f1.png', tMs: 2 },
        { path: '/work/f2.png', tMs: 1000 },
      ],
      1500,
    )
    expect(manifest).toContain('f0.png')
    expect(manifest).toContain('f1.png')
    expect(manifest).toContain('f2.png')
    const durations = manifest
      .split('\n')
      .filter(line => line.startsWith('duration '))
      .map(line => Number.parseFloat(line.slice('duration '.length)))
    expect(durations.reduce((sum, d) => sum + d, 0)).toBeCloseTo(1.5, 5)
  })

  it('handles a single frame and clamps non-positive minFrameDurationSec above zero', () => {
    const manifest = buildConcatManifest(
      [
        { path: '/work/only.png', tMs: 0 },
      ],
      0,
      0,
    )
    expect(manifest).toBe([
      'file \'/work/only.png\'',
      'duration 0.000001',
      'file \'/work/only.png\'',
      '',
    ].join('\n'))
  })

  it('rejects an empty frame list', () => {
    expect(() => buildConcatManifest([], 1000)).toThrow(/without captured frames/i)
  })
})

describe('buildVideoFilterGraph', () => {
  it('rejects an empty output list', () => {
    expect(() => buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [],
      durationSec: 5,
      loopCrossfadeSec: 0,
      zoompan: { z: '1', x: '0', y: '0' },
    })).toThrow(/without outputs/i)
  })

  it('composites frame-indexed sprites once before splitting 2x and 1x branches', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
        { width: 1280, height: 800 },
      ],
      durationSec: 9.5,
      loopCrossfadeSec: 1,
      zoompan: { z: '1.5', x: '0', y: '0' },
      pointer: {
        spriteSize: 144,
        layers: [
          { x: 'if(lt(n,2),2,4)', y: '20' },
          { x: '15', y: '30' },
        ],
      },
    })
    expect(graph.outputMaps).toEqual(['[v0]', '[v1]'])
    expect(graph.totalOutputSec).toBeCloseTo(10.5, 5)
    expect(graph.filterComplex).toContain('[0:v]fps=30[screen0];[1:v]split=2')
    expect(graph.filterComplex).toContain('[screen0][sprite0]overlay=x=\'if(lt(n,2),2,4)\':y=\'20\':eval=frame:format=rgb[screen1]')
    expect(graph.filterComplex).toContain('[screen1][sprite1]overlay=x=\'15\':y=\'30\':eval=frame:format=rgb,format=gbrp,split=2[src0][src1]')
    expect(graph.filterComplex).toContain('[2:v]format=rgb24,fps=30,trim=duration=1.000,setpts=PTS-STARTPTS,split=2[firstSrc0][firstSrc1]')
    expect(graph.filterComplex).toContain('[src0]scale=w=\'max(2560,round(2560*1.5))\'')
    expect(graph.filterComplex).toContain('[src1]scale=w=\'max(1280,round(1280*1.5))\'')
    expect(graph.filterComplex).toContain('[main0][firstSrc0]xfade=transition=fade:duration=1.000:offset=9.500')
    expect(graph.filterComplex).toContain('[firstSrc1]scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int[first1]')
    expect(graph.filterComplex).toContain('[main1][first1]xfade=transition=fade:duration=1.000:offset=9.500')
  })

  it('maps the static 2x branch directly and scales only the 1x branch when splitting', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
        { width: 1280, height: 800 },
      ],
      durationSec: 9.5,
      loopCrossfadeSec: 1,
      zoompan: { z: '1', x: '0', y: '0' },
    })
    expect(graph.outputMaps).toEqual(['[v0]', '[v1]'])
    expect(graph.totalOutputSec).toBeCloseTo(10.5, 5)
    expect(graph.filterComplex).toContain('[0:v]fps=30,format=gbrp,split=2[src0][src1]')
    expect(graph.filterComplex).toContain('[src0]trim=duration=9.500,setpts=PTS-STARTPTS,format=rgb24,tpad=stop_mode=clone:stop_duration=1.000[main0]')
    expect(graph.filterComplex).toContain('[src1]scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int,trim=duration=9.500')
    expect(graph.filterComplex).not.toContain('scale=2560:1600')
    expect(graph.filterComplex).not.toContain('zoompan=')
    expect(graph.filterComplex).toContain('scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v0]')
    expect(graph.filterComplex).toContain('scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v1]')
  })

  it('omits the xfade branch for multi-output clips when loopCrossfadeSec is zero', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
        { width: 1280, height: 800 },
      ],
      durationSec: 8,
      loopCrossfadeSec: 0,
      zoompan: { z: '1', x: '0', y: '0' },
    })
    expect(graph.outputMaps).toEqual(['[v0]', '[v1]'])
    expect(graph.totalOutputSec).toBeCloseTo(8, 5)
    expect(graph.filterComplex).not.toContain('xfade')
    expect(graph.filterComplex).toContain('[0:v]fps=30,format=gbrp,split=2[src0][src1]')
    expect(graph.filterComplex).toContain('[src0]trim=duration=8.000,setpts=PTS-STARTPTS,scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v0]')
    expect(graph.filterComplex).toContain('[src1]scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int,trim=duration=8.000,setpts=PTS-STARTPTS,scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v1]')
  })

  it('omits split when encoding a single output', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
      ],
      durationSec: 8,
      loopCrossfadeSec: 0,
      zoompan: { z: '1', x: '0', y: '0' },
    })
    expect(graph.outputMaps).toEqual(['[v0]'])
    expect(graph.filterComplex).not.toContain('split=')
    expect(graph.filterComplex).toContain('format=yuv420p[v0]')
  })
})

describe('buildEncodeArgs', () => {
  const options = {
    manifestPath: '/work/concat.txt',
    firstFramePath: '/work/frame_00000.png',
    fps: 30,
    sourceWidth: 2560,
    sourceHeight: 1600,
    durationSec: 9.5,
    loopCrossfadeSec: 1,
    zoompan: { z: '1', x: '0', y: '0' },
    crf: 12,
    preset: 'veryslow',
    outputs: [
      { width: 2560, height: 1600, outPath: '/out/clip-dark-2x.mp4' },
      { width: 1280, height: 800, outPath: '/out/clip-dark.mp4' },
    ],
  }
  const valueAfter = (args: string[], flag: string) => args[args.indexOf(flag) + 1]
  const valuesAfter = (args: string[], flag: string) => args.flatMap((arg, index) => (arg === flag
    ? [args[index + 1]!]
    : []))

  it('encodes both 2x and 1x outputs in one ffmpeg invocation with shared inputs', () => {
    const args = buildEncodeArgs(options)
    expect(args.slice(0, 7)).toEqual([
      '-y',
      '-f',
      'concat',
      '-safe',
      '0',
      '-i',
      '/work/concat.txt',
    ])
    expect(args.filter(arg => arg === '-i')).toHaveLength(2)
    expect(args).toContain('/work/frame_00000.png')
    expect(valuesAfter(args, '-map')).toEqual(['[v0]', '[v1]'])
    expect(valuesAfter(args, '-profile:v')).toEqual(['high', 'high'])
    expect(valuesAfter(args, '-level:v')).toEqual(['5.1', '5.1'])
    expect(valuesAfter(args, '-crf')).toEqual(['12', '12'])
    expect(valuesAfter(args, '-preset')).toEqual(['veryslow', 'veryslow'])
    expect(valuesAfter(args, '-x264-params')).toEqual(['deblock=-2,-2:aq-mode=2:ref=4:bframes=3', 'deblock=-2,-2:aq-mode=2:ref=4:bframes=3'])
    expect(valuesAfter(args, '-t')).toEqual(['1.000', '10.500', '10.500'])
    expect(valueAfter(args, '-filter_complex')).toContain('split=2[src0][src1]')
    expect(valueAfter(args, '-filter_complex')).toContain('scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int')
    expect(args).toContain('/out/clip-dark-2x.mp4')
    expect(args.at(-1)).toBe('/out/clip-dark.mp4')
    expect(args.filter(arg => arg === '-an')).toHaveLength(2)
  })

  it('uses per-frame Lanczos scale and crop for zoomed clips across both output branches', () => {
    const zoompan = { z: '(2560/if(lt(n,30),2560,1280))', x: 'if(lt(n,30),0,640)', y: '0' }
    const filterComplex = valueAfter(buildEncodeArgs({ ...options, zoompan }), '-filter_complex')!
    // Source dimensions stay 2560x1600 so camera pixel coordinates map identically at both output sizes.
    expect(filterComplex).toContain(`[src0]scale=w='max(2560,round(2560*${zoompan.z}))':h='max(1600,round(1600*${zoompan.z}))':eval=frame:flags=lanczos+accurate_rnd+full_chroma_int`)
    expect(filterComplex).toContain(`crop=w=2560:h=1600:x='min(iw-ow,max(0,(${zoompan.x})*(iw/2560)))':y='min(ih-oh,max(0,(0)*(ih/1600)))'`)
    expect(filterComplex).toContain(`[src1]scale=w='max(1280,round(1280*${zoompan.z}))':h='max(800,round(800*${zoompan.z}))':eval=frame:flags=lanczos+accurate_rnd+full_chroma_int`)
    expect(filterComplex).toContain(`crop=w=1280:h=800:x='min(iw-ow,max(0,(${zoompan.x})*(iw/2560)))':y='min(ih-oh,max(0,(0)*(ih/1600)))'`)
  })

  it('reads no second input when the clip has no loop crossfade', () => {
    const args = buildEncodeArgs({ ...options, loopCrossfadeSec: 0 })
    expect(args.filter(arg => arg === '-i')).toHaveLength(1)
    expect(args).not.toContain('/work/frame_00000.png')
    expect(args).not.toContain('-loop')
    expect(valuesAfter(args, '-t')).toEqual(['9.500', '9.500'])
  })
})

describe('resolveZoomWaitMs', () => {
  it('adds the default settle pause after the camera transition', () => {
    expect(resolveZoomWaitMs()).toEqual({
      transitionMs: DEFAULT_ZOOM_TRANSITION_MS,
      waitMs: DEFAULT_ZOOM_TRANSITION_MS + DEFAULT_ZOOM_SETTLE_MS,
    })
  })

  it('honors explicit transitionMs and settleMs, clamping negative values to zero', () => {
    expect(resolveZoomWaitMs({ transitionMs: 600, settleMs: 0 })).toEqual({
      transitionMs: 600,
      waitMs: 600,
    })
    expect(resolveZoomWaitMs({ transitionMs: -100, settleMs: -50 })).toEqual({
      transitionMs: 0,
      waitMs: 0,
    })
  })

  it('returns zero waitMs when waitForTransition is false', () => {
    expect(resolveZoomWaitMs({ transitionMs: 500, settleMs: 400, waitForTransition: false })).toEqual({
      transitionMs: 500,
      waitMs: 0,
    })
  })
})

describe('resolveScreencastTimestampMs', () => {
  it('anchors compositor epoch timestamps directly to startEpochMs without baking in PNG encode latency', () => {
    const startEpochMs = 1_797_480_000_000
    // Frame 1 was painted 20ms after start, but PNG encoding + CDP took 180ms (arrivalMs = 200).
    expect(resolveScreencastTimestampMs((startEpochMs + 20) / 1000, 200, startEpochMs)).toBeCloseTo(20, 4)
    // Frame 2 was painted 53.3ms after start, arriving at 245ms.
    expect(resolveScreencastTimestampMs((startEpochMs + 53.3) / 1000, 245, startEpochMs)).toBeCloseTo(53.3, 4)
    // A slightly negative compositor timestamp (painted right before startEpochMs) clamps to 0.
    expect(resolveScreencastTimestampMs((startEpochMs - 5) / 1000, 40, startEpochMs)).toBe(0)
    // Heavy CPU encode stall (e.g. 4s) still trusts the valid compositor timestamp.
    expect(resolveScreencastTimestampMs((startEpochMs + 500) / 1000, 4500, startEpochMs)).toBeCloseTo(500, 4)
  })

  it('falls back to arrivalMs when metadata timestamp is missing, non-finite, or diverges from wall clock', () => {
    const startEpochMs = 1_797_480_000_000
    expect(resolveScreencastTimestampMs(undefined, 250, startEpochMs)).toBe(250)
    expect(resolveScreencastTimestampMs(Number.NaN, 300, startEpochMs)).toBe(300)
    expect(resolveScreencastTimestampMs(0, 320, startEpochMs)).toBe(320)
    // Non-epoch uptime timestamp (500s vs 1.79e9s Unix epoch) falls back to arrivalMs.
    expect(resolveScreencastTimestampMs(500, 400, startEpochMs)).toBe(400)
    // Compositor timestamp far behind arrival (> 10s encode lag) falls back to arrivalMs.
    expect(resolveScreencastTimestampMs((startEpochMs + 100) / 1000, 12_000, startEpochMs)).toBe(12_000)
    // Compositor timestamp far in the future (> 2s ahead of arrivalMs) falls back to arrivalMs.
    expect(resolveScreencastTimestampMs((startEpochMs + 5000) / 1000, 450, startEpochMs)).toBe(450)
    // Negative arrivalMs clamps to 0.
    expect(resolveScreencastTimestampMs(undefined, -10, startEpochMs)).toBe(0)
  })
})

describe('resolveCaptureSlowdown and slowdown retiming', () => {
  it('parses valid values, clamps upper bound to 8, and falls back on invalid inputs', () => {
    expect(resolveCaptureSlowdown(undefined)).toBe(DEFAULT_CAPTURE_SLOWDOWN)
    expect(resolveCaptureSlowdown('')).toBe(DEFAULT_CAPTURE_SLOWDOWN)
    expect(resolveCaptureSlowdown('0.5')).toBe(DEFAULT_CAPTURE_SLOWDOWN)
    expect(resolveCaptureSlowdown('abc')).toBe(DEFAULT_CAPTURE_SLOWDOWN)
    expect(resolveCaptureSlowdown('1')).toBe(1)
    expect(resolveCaptureSlowdown('4')).toBe(4)
    expect(resolveCaptureSlowdown(12)).toBe(8)
  })

  it('scales retimed captured frames back to 1.0x playback speed', () => {
    const frames = [
      { path: 'f0.png', tMs: 0 },
      { path: 'f1.png', tMs: 300 },
      { path: 'f2.png', tMs: 600 },
    ]
    expect(retimeCapturedFrames(frames, [], 3)).toEqual([
      { path: 'f0.png', tMs: 0 },
      { path: 'f1.png', tMs: 100 },
      { path: 'f2.png', tMs: 200 },
    ])
  })
})

describe('measureClipSmoothness', () => {
  it('passes when active drag frames stay above minMotionFps and ignores long static dwells', () => {
    // 2 seconds of static dwell followed by a smooth 300ms drag at ~30fps (33ms spacing).
    const frames = [
      { path: 'f0.png', tMs: 0 },
      { path: 'f1.png', tMs: 2000 },
      ...Array.from({ length: 10 }, (_, i) => ({
        path: `d${i}.png`,
        tMs: 2033 + i * 33,
      })),
    ]
    const report = measureClipSmoothness(
      frames,
      [
        { label: 'drag', startMs: 6000, endMs: 6990 },
      ],
      [],
      3,
      18,
    )
    expect(report.smooth).toBe(true)
    expect(report.motionWindowsChecked).toBe(1)
    expect(report.violations).toEqual([])
    expect(report.maxGapMs).toBeLessThanOrEqual(40)
  })

  it('fails when a continuous drag drops multiple frames', () => {
    const frames = [
      { path: 'f0.png', tMs: 0 },
      { path: 'f1.png', tMs: 100 },
      { path: 'f2.png', tMs: 240 },
      { path: 'f3.png', tMs: 300 },
    ]
    const report = measureClipSmoothness(
      frames,
      [
        { label: 'drag', startMs: 100, endMs: 300 },
      ],
      [],
      1,
      18,
    )
    expect(report.smooth).toBe(false)
    expect(report.worstWindowLabel).toBe('drag')
    expect(report.maxGapMs).toBe(140)
    expect(report.violations).toHaveLength(1)
  })

  it('allows legitimate discrete step spacing (e.g. typing or wheel ticks) while still catching real stalls', () => {
    // 95ms typing cadence: frames spaced 100ms apart pass; a 220ms stall fails.
    const smoothTyping = [
      { path: 't0.png', tMs: 0 },
      { path: 't1.png', tMs: 100 },
      { path: 't2.png', tMs: 200 },
      { path: 't3.png', tMs: 300 },
    ]
    const passReport = measureClipSmoothness(
      smoothTyping,
      [
        {
          label: 'typing',
          startMs: 0,
          endMs: 300,
          expectedStepMs: 95,
        },
      ],
      [],
      1,
      18,
    )
    expect(passReport.smooth).toBe(true)

    const stalledTyping = [
      { path: 't0.png', tMs: 0 },
      { path: 't1.png', tMs: 220 },
      { path: 't2.png', tMs: 300 },
    ]
    const failReport = measureClipSmoothness(
      stalledTyping,
      [
        {
          label: 'typing',
          startMs: 0,
          endMs: 300,
          expectedStepMs: 95,
        },
      ],
      [],
      1,
      18,
    )
    expect(failReport.smooth).toBe(false)
    expect(failReport.violations[0]?.label).toBe('typing')
  })

  it('ignores stationary pauses and IPC gaps outside explicit motion windows', () => {
    const frames = [
      { path: 'a0.png', tMs: 0 },
      { path: 'a1.png', tMs: 33 },
      { path: 'a2.png', tMs: 66 },
      { path: 'a3.png', tMs: 176 },
      { path: 'a4.png', tMs: 209 },
    ]
    const report = measureClipSmoothness(frames, [], [], 1, 12)
    expect(report.smooth).toBe(true)
    expect(report.violations).toEqual([])
  })

  it('tolerates smoothstep ease-in/ease-out edge deadzones while still failing on empty or mid-drag stalls', () => {
    // First paint arrives 65ms after drag start (smoothstep subpixel deadzone), then 33ms cadence.
    const easeInFrames = [
      { path: 'e0.png', tMs: 80 },
      { path: 'e1.png', tMs: 165 },
      { path: 'e2.png', tMs: 198 },
      { path: 'e3.png', tMs: 231 },
      { path: 'e4.png', tMs: 264 },
    ]
    expect(measureClipSmoothness(easeInFrames, [
      { label: 'drag', startMs: 100, endMs: 320 },
    ], [], 1, 12).smooth).toBe(true)

    // Zero inner frames across a 300ms drag still fails.
    expect(measureClipSmoothness([
      { path: 'f0.png', tMs: 0 },
    ], [
      { label: 'drag', startMs: 100, endMs: 400 },
    ], [], 1, 12).smooth).toBe(false)

    // Abnormally long leading freeze (> 2.5x limit) still fails even when inner frames are smooth.
    const longLeadFreeze = [
      { path: 'l0.png', tMs: 0 },
      { path: 'l1.png', tMs: 360 },
      { path: 'l2.png', tMs: 393 },
      { path: 'l3.png', tMs: 426 },
    ]
    expect(measureClipSmoothness(longLeadFreeze, [
      { label: 'drag', startMs: 100, endMs: 440 },
    ], [], 1, 12).smooth).toBe(false)

    // Motion windows shorter than 150ms are skipped, and minMotionFps <= 0 disables the gate.
    expect(measureClipSmoothness([
      { path: 'f0.png', tMs: 0 },
    ], [
      { label: 'short', startMs: 100, endMs: 220 },
    ], [], 1, 12)).toMatchObject({
      smooth: true,
      motionWindowsChecked: 0,
    })
    expect(measureClipSmoothness([
      { path: 'f0.png', tMs: 0 },
    ], [
      { label: 'drag', startMs: 100, endMs: 500 },
    ], [], 1, 0).smooth).toBe(true)
  })

  it('scales shortenWait keepMs and typeText keystroke delay by captureSlowdown, and the expected step by the pace', async () => {
    let clock = 0
    const typed: Array<{ text: string, delay: number }> = []
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), {
      nowMs: () => clock,
      waitCuts: [],
      motionWindows: [],
      captureSlowdown: 3,
      pace: 1.25,
      page: {
        keyboard: {
          type: async (text: string, opts?: { delay?: number }) => {
            typed.push({ text, delay: opts?.delay ?? 0 })
            clock += 600
          },
        },
      },
    })

    // At 3x captureSlowdown, keepMs=200 keeps 600ms capture time (300ms each end) -> 200ms playback.
    await recorder.shortenWait(200, async () => {
      clock = 2000
    })
    const waitCuts = (recorder as unknown as { waitCuts: Array<{ startMs: number, endMs: number }> }).waitCuts
    expect(waitCuts).toEqual([
      { startMs: 300, endMs: 1700 },
    ])
    expect(retimeAfterWaitCuts(2000, waitCuts) / 3).toBe(200)

    await recorder.typeText('hi', 50)
    expect(typed).toEqual([
      { text: 'hi', delay: 150 },
    ])
    const motionWindows = (recorder as unknown as { motionWindows: Array<{ label: string, startMs: number, endMs: number, expectedStepMs?: number }> }).motionWindows
    expect(motionWindows).toEqual([
      {
        label: 'typing',
        startMs: 2000,
        endMs: 2600,
        // A scripted keystroke of 50 ms plays for 62.5 ms at a pace of 1.25.
        expectedStepMs: 62.5,
      },
    ])
  })
})

describe('SiteVideoRecorder.highlightRect', () => {
  it('states the outline animation in scripted time, because the recorder already slows the page animations', async () => {
    const evaluated: unknown[] = []
    const timeouts: number[] = []
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), {
      captureSlowdown: 4,
      pace: 1.25,
      highlightCount: 0,
      page: {
        evaluate: async (_fn: unknown, arg: unknown) => {
          evaluated.push(arg)
        },
        waitForTimeout: async (ms: number) => {
          timeouts.push(ms)
        },
      },
    })
    await recorder.highlightRect({ x: 10, y: 20, width: 100, height: 30 }, { holdMs: 1800 })
    // The page runs its animations at a quarter speed, so 1800 ms of animation lasts as long as the wait.
    expect(evaluated[0]).toMatchObject({
      durationMs: 1800,
      padding: 6,
      box: { x: 10, y: 20, width: 100, height: 30 },
    })
    expect(timeouts).toEqual([1800 * 4])
    // The second evaluation removes the outline after its animation finished.
    expect(evaluated[1]).toBe('lm-video-highlight-1')
  })

  it('refuses an empty rectangle', async () => {
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), { captureSlowdown: 4, pace: 1.25, highlightCount: 0 })
    await expect(recorder.highlightRect({ x: 0, y: 0, width: 0, height: 10 })).rejects.toThrow('empty rectangle')
  })
})

describe('SiteVideoRecorder decoupled acks, animation slowdown, and strict smoothness gate', () => {
  it('acks immediately below maxPendingWrites, defers above cap, sets/restores animation rate, and enforces strictSmoothness before encoding', async () => {
    const cdpCalls: Array<{ method: string, params?: unknown }> = []
    let frameHandler: ((event: { sessionId: number, data: string, metadata?: { timestamp?: number } }) => void) | undefined
    const cdp = {
      on: (event: string, handler: (payload: { sessionId: number, data: string, metadata?: { timestamp?: number } }) => void) => {
        if (event === 'Page.screencastFrame')
          frameHandler = handler
      },
      send: async (method: string, params?: unknown) => {
        cdpCalls.push({ method, params })
      },
      detach: async () => {},
    }
    const validPng = Buffer.alloc(32)
    validPng.writeUInt32BE(2560, 16)
    validPng.writeUInt32BE(1600, 20)
    const waited: number[] = []
    const page = {
      context: () => ({
        newCDPSession: async () => cdp,
      }),
      evaluate: async () => {},
      screenshot: async () => validPng,
      waitForTimeout: async (ms: number) => {
        waited.push(ms)
      },
      mouse: {
        move: async () => {},
      },
    }
    const tmpRoot = resolve(fileURLToPath(new URL('../../.tmp', import.meta.url)))
    mkdirSync(tmpRoot, { recursive: true })
    const workDir = mkdtempSync(join(tmpRoot, 'recorder-smooth-'))
    try {
      const recorder = await SiteVideoRecorder.start(page as never, {
        workDir,
        viewport: VIEWPORT,
        scaleFactor: 2,
        showCursor: false,
        loopCrossfadeMs: 0,
        captureSlowdown: 3,
        maxPendingWrites: 2,
        minMotionFps: 18,
        strictSmoothness: true,
      })

      expect(cdpCalls).toContainEqual({ method: 'Animation.enable', params: undefined })
      expect(cdpCalls).toContainEqual({
        method: 'Animation.setPlaybackRate',
        params: { playbackRate: 1 / 3 },
      })

      await recorder.wait(100)
      expect(waited).toEqual([300])

      // Hold writes open to verify first 2 acks fire immediately and 3rd defers until a write completes.
      const resolvers: Array<() => void> = []
      ;(recorder as unknown as { recordPngAsync: () => Promise<void> }).recordPngAsync = () => new Promise<void>((resolve) => {
        resolvers.push(resolve)
      })
      frameHandler!({
        sessionId: 10,
        data: validPng.toString('base64'),
        metadata: { timestamp: 100.0 },
      })
      frameHandler!({
        sessionId: 11,
        data: validPng.toString('base64'),
        metadata: { timestamp: 100.1 },
      })
      frameHandler!({
        sessionId: 12,
        data: validPng.toString('base64'),
        metadata: { timestamp: 100.2 },
      })

      const ackedIds = () => cdpCalls
        .filter(c => c.method === 'Page.screencastFrameAck')
        .map(c => (c.params as { sessionId: number }).sessionId)

      expect(ackedIds()).toEqual([10, 11])
      resolvers[0]!()
      await Promise.resolve()
      await Promise.resolve()
      // Still 2 writes in flight (at maxPendingWrites), so session 12 stays deferred.
      expect(ackedIds()).toEqual([10, 11])
      resolvers[1]!()
      await Promise.resolve()
      await Promise.resolve()
      // Now 1 write in flight (< maxPendingWrites), so session 12 flushes.
      expect(ackedIds()).toEqual([10, 11, 12])
      resolvers[2]!()

      // Inject a motion window with zero frames inside to trigger ClipSmoothnessError before ffmpeg runs.
      ;(recorder as unknown as { motionWindows: Array<{ label: string, startMs: number, endMs: number }> }).motionWindows.push({
        label: 'drag',
        startMs: 0,
        endMs: 1200,
      })
      ;(recorder as unknown as { recordPngAsync: () => Promise<void> }).recordPngAsync = async () => {}

      await expect(recorder.finish({
        largeVideo: join(workDir, 'large.mp4'),
        smallVideo: join(workDir, 'small.mp4'),
        poster: join(workDir, 'poster.png'),
      })).rejects.toBeInstanceOf(ClipSmoothnessError)

      expect(cdpCalls).toContainEqual({
        method: 'Animation.setPlaybackRate',
        params: { playbackRate: 1 },
      })
    }
    finally {
      rmSync(workDir, { recursive: true, force: true })
    }
  })
})
