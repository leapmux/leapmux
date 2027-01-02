import type { CanvasPlaybackOptions } from './canvasPlayback'
import type { MediaRecordedStill } from '~/generated/proto/leapmux/v1/media_pb'
import { create } from '@bufbuild/protobuf'
import { render } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MediaRecordedStillSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { deferred, flush } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { createCanvasPlayback } from './canvasPlayback'

/** The still number `index` of a recording with one still each second. */
function still(index: number) {
  return create(MediaRecordedStillSchema, {
    index,
    offsetMs: BigInt(index * 1000),
    mediaType: 'image/jpeg',
    image: Uint8Array.of(index),
  })
}

describe('createCanvasPlayback', () => {
  const callbacks = { onPosition: vi.fn(), onShown: vi.fn(), onEnd: vi.fn(), onError: vi.fn() }

  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
    installBrowserCanvasStubs()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  function mount(overrides: Partial<CanvasPlaybackOptions> = {}) {
    const frameAt = vi.fn(async (atMs: number): Promise<MediaRecordedStill | undefined> => still(Math.floor(atMs / 1000)))
    const stage = document.createElement('div')
    vi.spyOn(stage, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 640, 400))
    const playback = createCanvasPlayback({
      ...callbacks,
      stage: () => stage,
      reader: { frameAt, readAhead: vi.fn() },
      durationMs: 3000,
      saves: 'index',
      ...overrides,
    })
    render(() => playback.View())
    return { playback, frameAt }
  }

  it('shows the last of the positions that the user asked for during one slow read', async () => {
    const { playback, frameAt } = mount()
    const slow = deferred<MediaRecordedStill>()
    frameAt.mockReturnValueOnce(slow.promise)
    void playback.show(0)
    void playback.show(1000)
    const last = playback.show(2000)
    expect(frameAt).toHaveBeenCalledOnce()
    slow.resolve(still(0))
    await last
    expect(playback.frameIndex()).toBe(2)
    expect(frameAt.mock.calls).toEqual([[0], [2000]])
    expect(callbacks.onShown).toHaveBeenCalledOnce()
  })

  it('reports the end one time, and plays no more after it', async () => {
    const { playback } = mount()
    await playback.show(2900)
    playback.start(2900)
    await vi.advanceTimersByTimeAsync(1000)
    expect(callbacks.onEnd).toHaveBeenCalledOnce()
    expect(callbacks.onPosition).toHaveBeenLastCalledWith(3000)

    callbacks.onPosition.mockClear()
    await playback.show(0)
    await vi.advanceTimersByTimeAsync(1000)
    expect(callbacks.onPosition).not.toHaveBeenCalled()
  })

  it('goes on from a position that the user chose while it plays', async () => {
    const { playback } = mount()
    await playback.show(0)
    playback.start(0)
    await vi.advanceTimersByTimeAsync(100)
    await playback.show(2000)
    await vi.advanceTimersByTimeAsync(100)
    const [at] = callbacks.onPosition.mock.lastCall!
    expect(at).toBeGreaterThan(2000)
    expect(at).toBeLessThan(2200)
  })

  it('reports a read that fails, and says nothing after the player closed', async () => {
    const { playback, frameAt } = mount()
    frameAt.mockRejectedValueOnce(new Error('the Worker is away'))
    await playback.show(0)
    expect(callbacks.onError).toHaveBeenCalledExactlyOnceWith('Cannot read the recording: the Worker is away')
    expect(callbacks.onShown).not.toHaveBeenCalled()

    const late = deferred<MediaRecordedStill>()
    frameAt.mockReturnValueOnce(late.promise)
    const shown = playback.show(1000)
    playback.dispose()
    late.reject(new Error('the channel closed'))
    await shown
    await flush()
    expect(callbacks.onError).toHaveBeenCalledOnce()
  })

  it.each([
    ['index', { mode: 'index', frameIndex: 1, offsetMs: 1000 }],
    ['image', { mode: 'image', offsetMs: 1000, imageBytes: Uint8Array.of(1), mediaType: 'image/jpeg', width: 1280, height: 800 }],
  ] as const)('gives the picture that shows for Save Frame, as its %s', async (saves, frame) => {
    const { playback } = mount({ saves })
    expect(playback.canSaveFrame()).toBe(false)
    expect(await playback.frame()).toBeUndefined()
    await playback.show(1400)
    expect(playback.canSaveFrame()).toBe(true)
    expect(await playback.frame()).toEqual(frame)
  })

  it('offers no frame when it saves nothing, as while a video loads', async () => {
    const { playback } = mount({ saves: 'nothing' })
    await playback.show(0)
    expect(playback.frameIndex()).toBe(0)
    expect(playback.canSaveFrame()).toBe(false)
  })
})
