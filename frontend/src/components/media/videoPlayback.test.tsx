import { render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred, flush } from '~/test-support/async'
import { createVideoPlayback } from './videoPlayback'

describe('createVideoPlayback', () => {
  const callbacks = {
    onPosition: vi.fn(),
    onShown: vi.fn(),
    onEnd: vi.fn(),
    onError: vi.fn(),
    onPause: vi.fn(),
    onUndecodable: vi.fn(),
  }
  const revokeObjectURL = vi.fn()
  let paused: boolean
  let play: ReturnType<typeof vi.fn<() => Promise<void>>>

  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
    vi.stubGlobal('URL', { ...URL, createObjectURL: () => 'blob:mock-mp4', revokeObjectURL })
    paused = true
    play = vi.fn(async () => {
      paused = false
    })
    vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(play)
    vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {
      paused = true
    })
    vi.spyOn(HTMLMediaElement.prototype, 'paused', 'get').mockImplementation(() => paused)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  function mount() {
    const playback = createVideoPlayback({
      ...callbacks,
      stage: () => document.createElement('div'),
      file: new Blob([Uint8Array.of(1)]),
      stillOffsetsMs: [0n, 1000n],
      testId: 'video',
    })
    render(() => playback.View())
    return { playback, video: screen.getByTestId('video') as HTMLVideoElement }
  }

  it.each<[string, (start: ReturnType<typeof deferred<void>>) => void]>([
    ['begins to play', start => start.resolve()],
    ['rejects the start, as for each pause', start => start.reject(new DOMException('interrupted by pause()', 'AbortError'))],
  ])('reports nothing when the video %s after the user stopped it', async (_case, settleStart) => {
    const start = deferred<void>()
    play.mockReturnValueOnce(start.promise)
    const { playback } = mount()
    playback.start(0)
    playback.stop()
    settleStart(start)
    await flush()
    await vi.advanceTimersByTimeAsync(200)
    for (const callback of Object.values(callbacks))
      expect(callback).not.toHaveBeenCalled()
  })

  it('reports one time that the web browser cannot decode the video', () => {
    const { video } = mount()
    Object.defineProperty(video, 'videoWidth', { value: 0 })
    video.dispatchEvent(new Event('loadedmetadata'))
    video.dispatchEvent(new Event('error'))
    expect(callbacks.onUndecodable).toHaveBeenCalledOnce()
  })

  it('stops, and releases the file, when the player closes', async () => {
    const { playback } = mount()
    playback.start(0)
    await flush()
    callbacks.onPosition.mockClear()
    playback.dispose()
    await vi.advanceTimersByTimeAsync(200)
    expect(callbacks.onPosition).not.toHaveBeenCalled()
    expect(callbacks.onPause).not.toHaveBeenCalled()
    expect(paused).toBe(true)
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:mock-mp4')
  })

  it('gives the index of the last still before the position', async () => {
    const { playback, video } = mount()
    await playback.show(999)
    expect(playback.frameIndex()).toBe(0)
    await playback.show(1400)
    expect(playback.frameIndex()).toBe(1)
    expect(video.currentTime).toBeCloseTo(1.4)
  })
})
