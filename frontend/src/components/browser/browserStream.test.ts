import type { BrowserFrameDelivery } from './browserStream'
import type { BrowserEvent, BrowserPick, WatchBrowserRequestSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import type { FatalCloseInfo } from '~/lib/wsCloseCodes'
import type { FakeStreamChannel } from '~/test-support/channelStreamFake'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CLOSE_REASON_TOO_MANY_CONNECTIONS } from '~/generated/contracts/wire'
import { BrowserEventSchema, BrowserSessionStatus, WorkerBrowserService } from '~/generated/proto/leapmux/v1/browser_pb'
import { ChannelClass } from '~/generated/proto/leapmux/v1/channel_pb'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { fatalCloseError, fatalCloseMessage } from '~/lib/fatalCloseMessage'
import { probeMediaCodecs } from '~/lib/media/codecProbe'
import { STREAM_HEALTHY_AFTER_MS } from '~/lib/retry'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { createBrowserStore } from '~/stores/browser.store'
import { deferred } from '~/test-support/async'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'

vi.mock('~/lib/media/codecProbe', () => ({
  probeMediaCodecs: vi.fn(async () => ({ videoCodecs: [MediaCodec.H264, MediaCodec.JPEG], audioCodecs: [] })),
}))

type WatchBrowserChannel = FakeStreamChannel<typeof WatchBrowserRequestSchema, typeof BrowserEventSchema>

// The E2EE channel, driven from the test: each `stream` call opens a fake
// stream that the test feeds events to, fails, and ends.
const fixture = vi.hoisted(() => ({
  current: undefined as WatchBrowserChannel | undefined,
  fatalCloseInfo: vi.fn((_channelClass?: ChannelClass): FatalCloseInfo | null => null),
}))

function testChannel(): WatchBrowserChannel {
  if (!fixture.current)
    throw new Error('The test requires its channel fixture.')
  return fixture.current
}

vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    fatalCloseInfo: fixture.fatalCloseInfo,
    registerMediaStream: vi.fn(),
    unregisterMediaStream: vi.fn(),
    getOrOpenChannel: (workerId: string) => testChannel().channel.getOrOpenChannel(workerId),
    getOrOpenMediaChannel: (workerId: string) => testChannel().channel.getOrOpenChannel(workerId),
    stream: (...args: Parameters<WatchBrowserChannel['channel']['stream']>) => testChannel().channel.stream(...args),
  },
}))

const { openBrowserStream } = await import('./browserStream')

const VIEW = { width: 800, height: 600, devicePixelRatio: 2 }

function stateEvent(status = BrowserSessionStatus.READY): BrowserEvent {
  return create(BrowserEventSchema, {
    event: {
      case: 'state',
      value: { tabId: 'b1', status },
    },
  })
}

function frameEvent(seq: bigint): BrowserEvent {
  return create(BrowserEventSchema, {
    event: {
      case: 'frame',
      value: {
        pageId: 'p1',
        packet: {
          packet: {
            case: 'video',
            value: {
              seq,
              codec: MediaCodec.JPEG,
              keyframe: true,
              data: new Uint8Array([0xFF, 0xD8]),
            },
          },
        },
        deviceWidth: 1280,
        deviceHeight: 800,
      },
    },
  })
}

function pickEvent(pickId: string): BrowserEvent {
  return create(BrowserEventSchema, {
    event: {
      case: 'pick',
      value: {
        pickId,
        pageId: 'p1',
        ref: 'e42',
        block: '```leapmux-browser-pick\n```',
      },
    },
  })
}

describe('openBrowserStream', () => {
  let channel: WatchBrowserChannel
  const mediaChannels: MessageChannel[] = []

  /** The decoder of a pane, which gives each stream a new media port. */
  function decoder(acceptsCodec: (codec: MediaCodec) => boolean = () => true) {
    return {
      openPort: vi.fn((_attemptId: number) => {
        const media = new MessageChannel()
        mediaChannels.push(media)
        return media.port1
      }),
      acceptsCodec,
    }
  }

  beforeEach(() => {
    vi.useFakeTimers()
    // A jitter of exactly zero, so each reconnect waits its base delay.
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    channel = fakeStreamChannel(WorkerBrowserService.method.watchBrowser)
    fixture.current = channel
  })

  afterEach(() => {
    fixture.current = undefined
    fixture.fatalCloseInfo.mockReset()
    for (const { port1, port2 } of mediaChannels.splice(0)) {
      port1.close()
      port2.close()
    }
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  /** Let the async open chain (the channel, then the stream) run. */
  async function tick(ms = 0) {
    await vi.advanceTimersByTimeAsync(ms)
    await vi.advanceTimersByTimeAsync(0)
  }

  it('opens WatchBrowser on the Worker\'s channel with the tab, the view and no acknowledgement', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    expect(channel.channel.getOrOpenChannel).toHaveBeenCalledWith('w-1')
    expect(channel.channel.stream).toHaveBeenCalledWith('native-channel', WorkerBrowserService.method.watchBrowser, expect.anything())
    expect(channel.at(0).request).toEqual({
      tabId: 'b1',
      view: { width: 800, height: 600, devicePixelRatio: 2 },
    })
    handle.close()
  })

  it('keeps the inline stream on JPEG when the media port is unavailable', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => ({ openPort: () => undefined, acceptsCodec: () => true }),
    }, createBrowserStore())
    await tick()
    expect(channel.at(0).request.config).toBeUndefined()
    expect(channel.at(0).send).not.toHaveBeenCalled()
    handle.close()
  })

  it('states the codecs of the decoder in the request that opens each stream', async () => {
    const { channelManager } = await import('~/api/workerRpc')
    const mediaDecoder = decoder()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => mediaDecoder,
    }, createBrowserStore())
    await tick()
    channel.at(0).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)

    for (const index of [0, 1]) {
      expect(channel.at(index).request).toMatchObject({
        view: VIEW,
        config: {
          supportedCodecs: [MediaCodec.H264, MediaCodec.JPEG],
          maxWidth: 800,
          maxHeight: 600,
          devicePixelRatio: 2,
          enableStillPatches: true,
        },
      })
      expect(channel.at(index).request.feedback).toBeUndefined()
      expect(channel.at(index).send).not.toHaveBeenCalled()
      expect(channelManager.registerMediaStream).toHaveBeenNthCalledWith(
        index + 1,
        'native-channel',
        channel.at(index).handle.requestId,
        'browser',
        mediaDecoder.openPort.mock.calls[index]![0],
        mediaChannels[index]!.port1,
      )
    }
    handle.close()
  })

  it('opens the stream with JPEG when the probe is slower than the channel, and adds the codecs later', async () => {
    const probe = deferred<Awaited<ReturnType<typeof probeMediaCodecs>>>()
    vi.mocked(probeMediaCodecs).mockReturnValueOnce(probe.promise)
    const mediaDecoder = decoder()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => mediaDecoder,
    }, createBrowserStore())
    await tick()
    expect(channel.at(0).request.config?.supportedCodecs).toEqual([MediaCodec.JPEG])
    probe.resolve({ videoCodecs: [MediaCodec.AV1, MediaCodec.JPEG], audioCodecs: [] })
    await tick()
    expect(channel.at(0).send).toHaveBeenCalledExactlyOnceWith({
      tabId: 'b1',
      config: expect.objectContaining({ supportedCodecs: [MediaCodec.AV1, MediaCodec.JPEG] }),
    })
    handle.close()
  })

  it('sends no second configuration when a slow probe finds only JPEG', async () => {
    const probe = deferred<Awaited<ReturnType<typeof probeMediaCodecs>>>()
    vi.mocked(probeMediaCodecs).mockReturnValueOnce(probe.promise)
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => decoder(),
    }, createBrowserStore())
    await tick()
    probe.resolve({ videoCodecs: [MediaCodec.JPEG], audioCodecs: [] })
    await tick()
    expect(channel.at(0).send).not.toHaveBeenCalled()
    handle.close()
  })

  it('closes the media port when the stream cannot open', async () => {
    const port = { close: vi.fn() } as unknown as MessagePort
    channel.channel.stream.mockImplementationOnce(() => {
      throw new Error('The channel is not open.')
    })
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => ({ openPort: () => port, acceptsCodec: () => true }),
    }, createBrowserStore())
    await tick()
    expect(port.close).toHaveBeenCalledOnce()
    handle.close()
  })

  it('asks for a keyframe on the open stream without the codec that the decoder gave up', async () => {
    let failed: MediaCodec | undefined
    const mediaDecoder = decoder(codec => codec !== failed)
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => mediaDecoder,
    }, createBrowserStore())
    await tick()
    const attemptId = mediaDecoder.openPort.mock.calls[0]![0]
    failed = MediaCodec.H264
    handle.sendFeedback({ lastDecodedSeq: 0n, decodeQueueDepth: 0, requestKeyframe: true }, attemptId)
    // One update carries both. The Worker then makes the keyframe in a codec that the page decodes.
    expect(channel.at(0).send).toHaveBeenCalledExactlyOnceWith({
      tabId: 'b1',
      feedback: { lastDecodedSeq: 0n, decodeQueueDepth: 0, requestKeyframe: true },
      config: expect.objectContaining({ supportedCodecs: [MediaCodec.JPEG] }),
    })

    // The Worker has the shorter list now, so the next report does not repeat it.
    handle.sendFeedback({ lastDecodedSeq: 3n, decodeQueueDepth: 0, requestKeyframe: false }, attemptId)
    expect(channel.at(0).send.mock.lastCall![0]).not.toHaveProperty('config')
    expect(channel.streams).toHaveLength(1)
    expect(channel.at(0).cancel).not.toHaveBeenCalled()
    handle.close()
  })

  it('opens the stream again at once with a new media port, and reports no failure', async () => {
    const mediaDecoder = decoder()
    const store = createBrowserStore()
    const onReconnected = vi.fn()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      onReconnected,
      mediaDecoder: () => mediaDecoder,
    }, store)
    await tick()
    channel.at(0).message(stateEvent())
    handle.reopen()
    await tick()
    expect(channel.at(0).cancel).toHaveBeenCalledOnce()
    expect(channel.streams).toHaveLength(2)
    const attempts = mediaDecoder.openPort.mock.calls.map(([attemptId]) => attemptId)
    expect(attempts).toHaveLength(2)
    expect(attempts[1]).toBeGreaterThan(attempts[0]!)
    expect(store.connectionError('b1')).toBeFalsy()
    channel.at(1).message(stateEvent())
    expect(store.connection('b1')).toBe('open')
    expect(onReconnected).not.toHaveBeenCalled()
    handle.close()
  })

  it('opens no second stream when it reopens while it waits to reconnect or after it closes', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    channel.at(0).error(new Error('gone'))
    await tick()
    handle.reopen()
    await tick()
    expect(channel.streams).toHaveLength(1)
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams).toHaveLength(2)
    handle.close()
    handle.reopen()
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.maxMs)
    expect(channel.streams).toHaveLength(2)
  })

  it('passes state events to the store and frames to the handler, and no frame to the store', async () => {
    const store = createBrowserStore()
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, store)
    await tick()
    channel.at(0).message(stateEvent())
    channel.at(0).message(frameEvent(1n))

    expect(store.state('b1')?.status).toBe(BrowserSessionStatus.READY)
    expect(store.connection('b1')).toBe('open')
    expect(frames.map(delivery => delivery.seq)).toEqual([1n])
    handle.close()
  })

  it('passes a pick to the handler and leaves the stored state as it was', async () => {
    const store = createBrowserStore()
    const picks: BrowserPick[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      onPick: pick => picks.push(pick),
    }, store)
    await tick()
    channel.at(0).message(stateEvent())
    const before = store.state('b1')
    channel.at(0).message(pickEvent('k1'))
    channel.at(0).message(pickEvent('k2'))

    expect(picks.map(pick => pick.pickId)).toEqual(['k1', 'k2'])
    expect(store.state('b1')).toBe(before)
    handle.close()
  })

  it('drops a pick when the pane takes none', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    expect(() => channel.at(0).message(pickEvent('k1'))).not.toThrow()
    expect(store.connection('b1')).toBe('open')
    handle.close()
  })

  it('sends an acknowledgement without the view and the configuration', async () => {
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, createBrowserStore())
    await tick()
    for (let seq = 1n; seq <= 4n; seq++)
      channel.at(0).message(frameEvent(seq))
    frames[3]!.acknowledge()
    expect(channel.at(0).send).toHaveBeenLastCalledWith({ tabId: 'b1', feedback: { lastDecodedSeq: 4n, decodeQueueDepth: 0 } })
    handle.close()
  })

  // The Worker measures the room of the decoder by this depth, so a depth of 0 would bring more frames.
  it('repeats the depth of the last report in each acknowledgement, until the stream starts again', async () => {
    const frames: BrowserFrameDelivery[] = []
    const mediaDecoder = decoder()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
      mediaDecoder: () => mediaDecoder,
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(6n))
    handle.sendFeedback({ lastDecodedSeq: 5n, decodeQueueDepth: 3, requestKeyframe: false }, mediaDecoder.openPort.mock.calls[0]![0])
    frames[0]!.acknowledge()
    expect(channel.at(0).send).toHaveBeenLastCalledWith({ tabId: 'b1', feedback: { lastDecodedSeq: 6n, decodeQueueDepth: 3 } })

    channel.at(0).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    channel.at(1).message(frameEvent(1n))
    frames[1]!.acknowledge()
    expect(channel.at(1).send).toHaveBeenLastCalledWith({ tabId: 'b1', feedback: { lastDecodedSeq: 1n, decodeQueueDepth: 0 } })
    handle.close()
  })

  it('sends a new size as a follow-up with the same tab, and without a report', async () => {
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(1n))
    channel.at(0).message(frameEvent(2n))
    frames[1]!.acknowledge()
    handle.resize({ width: 1024.4, height: 700.6, devicePixelRatio: 1 })
    expect(channel.at(0).send).toHaveBeenLastCalledWith({
      tabId: 'b1',
      view: { width: 1024, height: 701, devicePixelRatio: 1 },
    })
    handle.close()
  })

  it('sends nothing for a resize to the same size or an older acknowledgement', async () => {
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, createBrowserStore())
    await tick()
    for (let seq = 1n; seq <= 3n; seq++)
      channel.at(0).message(frameEvent(seq))
    frames[2]!.acknowledge()
    channel.at(0).send.mockClear()
    frames[1]!.acknowledge()
    frames[2]!.acknowledge()
    handle.resize({ ...VIEW })
    expect(channel.at(0).send).not.toHaveBeenCalled()
    handle.close()
  })

  it('ignores an old delivery even when the new stream reuses its sequence', async () => {
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(1n))
    channel.at(0).error(new Error('gone'))
    expect(frames[0]?.isCurrent()).toBe(false)
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    channel.at(1).message(frameEvent(1n))

    frames[0]!.acknowledge()
    expect(channel.at(1).send).not.toHaveBeenCalled()
    frames[1]!.acknowledge()
    expect(channel.at(1).send).toHaveBeenLastCalledWith({ tabId: 'b1', feedback: { lastDecodedSeq: 1n, decodeQueueDepth: 0 } })
    handle.close()
  })

  it('marks the stream failed on an error, then reconnects after the backoff', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    channel.at(0).message(stateEvent())
    channel.at(0).error(new Error('The channel closed.'))
    await tick()

    expect(store.connection('b1')).toBe('error')
    expect(store.connectionError('b1')).toBe('The channel closed.')
    expect(channel.streams).toHaveLength(1)

    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs - 1)
    expect(channel.streams).toHaveLength(1)
    await tick(1)
    expect(channel.streams).toHaveLength(2)
    expect(store.connection('b1')).toBe('connecting')
    // A new stream numbers its frames from 1 again.
    expect(channel.at(1).request.feedback).toBeUndefined()
    handle.close()
  })

  it('reconnects after the Worker ends the stream', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    channel.at(0).end()
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams).toHaveLength(2)
    handle.close()
  })

  it('backs off longer after each failure, and starts over after a healthy stream', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    channel.at(0).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams).toHaveLength(2)
    channel.at(1).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams, 'the second wait is longer').toHaveLength(2)
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams).toHaveLength(3)

    await tick(STREAM_HEALTHY_AFTER_MS)
    channel.at(2).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams, 'a healthy stream resets the backoff').toHaveLength(4)
    handle.close()
  })

  it('retries when the channel cannot open', async () => {
    const store = createBrowserStore()
    channel.channel.getOrOpenChannel.mockRejectedValueOnce(new Error('The Worker is offline.'))
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    expect(store.connection('b1')).toBe('error')
    expect(store.connectionError('b1')).toBe('The Worker is offline.')
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams).toHaveLength(1)
    handle.close()
  })

  it('reports a reconnect on the first event of a stream that follows a failure, and not on the first stream', async () => {
    const onReconnected = vi.fn()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      onReconnected,
    }, createBrowserStore())
    await tick()
    channel.at(0).message(stateEvent())
    expect(onReconnected).not.toHaveBeenCalled()

    channel.at(0).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    // Open, but not answered yet: the Worker may still refuse it.
    expect(onReconnected).not.toHaveBeenCalled()
    channel.at(1).message(stateEvent())
    channel.at(1).message(frameEvent(1n))
    expect(onReconnected).toHaveBeenCalledOnce()
    handle.close()
  })

  it('cancels the stream on close, marks it idle, and never reconnects', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    channel.at(0).message(stateEvent())
    handle.close()

    expect(channel.at(0).cancel).toHaveBeenCalledOnce()
    expect(store.connection('b1')).toBe('idle')
    await tick(60_000)
    expect(channel.streams).toHaveLength(1)
  })

  it('stops a pending reconnect on close', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    channel.at(0).error(new Error('gone'))
    await tick()
    handle.close()
    await tick(60_000)
    expect(channel.streams).toHaveLength(1)
  })

  // The channel opens asynchronously; a pane hidden meanwhile must not get a
  // stream registered behind its back.
  it('opens no stream when closed while the channel opens', async () => {
    const opening = deferred<string>()
    channel.channel.getOrOpenChannel.mockReturnValueOnce(opening.promise)
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    handle.close()
    opening.resolve('chan-1')
    await tick()
    expect(channel.channel.stream).not.toHaveBeenCalled()
  })

  // The pane may report its size before the channel opens; the first request
  // must carry that size, or the Worker sizes the screencast for a stale pane.
  it('opens the stream with the newest size when the pane resizes before the channel opens', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    handle.resize({ width: 1024, height: 768, devicePixelRatio: 1 })
    await tick()
    expect(channel.at(0).request.view).toEqual({ width: 1024, height: 768, devicePixelRatio: 1 })
    expect(channel.at(0).send).not.toHaveBeenCalled()
    handle.close()
  })

  it('sends a size below zero as zero', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    handle.resize({ width: -5, height: -0.4, devicePixelRatio: 2 })
    expect(channel.at(0).send).toHaveBeenLastCalledWith(expect.objectContaining({
      view: { width: 0, height: 0, devicePixelRatio: 2 },
    }))
    handle.close()
  })

  it('sends a follow-up when only the device pixel ratio changes', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    handle.resize({ ...VIEW, devicePixelRatio: 3 })
    expect(channel.at(0).send).toHaveBeenCalledExactlyOnceWith({
      tabId: 'b1',
      view: { width: 800, height: 600, devicePixelRatio: 3 },
    })
    handle.close()
  })

  it('opens the next stream with a size that changed while it waited to reconnect', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    channel.at(0).error(new Error('gone'))
    await tick()
    handle.resize({ width: 500, height: 400, devicePixelRatio: 1 })
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.at(1).request).toEqual({
      tabId: 'b1',
      view: { width: 500, height: 400, devicePixelRatio: 1 },
    })
    handle.close()
  })

  it('keeps the highest seq delivered when frames arrive out of order', async () => {
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(3n))
    channel.at(0).message(frameEvent(2n))
    frames[0]!.acknowledge()
    frames[1]!.acknowledge()
    expect(channel.at(0).send).toHaveBeenCalledExactlyOnceWith({ tabId: 'b1', feedback: { lastDecodedSeq: 3n, decodeQueueDepth: 0 } })
    handle.close()
  })

  // The stream may be gone between the pane's paint and its acknowledgement;
  // the loop learns that through onError, never through the pane's call.
  it('keeps a follow-up that the stream refuses from reaching the pane', async () => {
    const frames: BrowserFrameDelivery[] = []
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: frame => frames.push(frame),
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(1n))
    channel.at(0).send.mockImplementation(() => {
      throw new Error('The stream is closed.')
    })
    expect(() => frames[0]!.acknowledge()).not.toThrow()
    expect(() => handle.resize({ width: 10, height: 10, devicePixelRatio: 1 })).not.toThrow()
    handle.close()
  })

  it('sends no follow-up while it waits to reconnect', async () => {
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(1n))
    channel.at(0).error(new Error('gone'))
    await tick()
    channel.at(0).send.mockClear()
    handle.resize({ width: 10, height: 10, devicePixelRatio: 1 })
    expect(channel.at(0).send).not.toHaveBeenCalled()
    handle.close()
  })

  it('states the end of a stream as the reason of its error', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    channel.at(0).end()
    await tick()
    expect(store.connection('b1')).toBe('error')
    expect(store.connectionError('b1')).toBe('The browser stream ended.')
    handle.close()
  })

  it('states a fallback reason when the channel fails with no Error', async () => {
    const store = createBrowserStore()
    channel.channel.getOrOpenChannel.mockRejectedValueOnce('offline')
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    expect(store.connection('b1')).toBe('error')
    expect(store.connectionError('b1')).toBe('Cannot reach the browser.')
    handle.close()
  })

  it('retries when the stream cannot open on an open channel', async () => {
    const store = createBrowserStore()
    channel.channel.stream.mockImplementationOnce(() => {
      throw new Error('The channel is not open.')
    })
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    expect(store.connectionError('b1')).toBe('The channel is not open.')
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    expect(channel.streams).toHaveLength(1)
    expect(store.connection('b1')).toBe('connecting')
    handle.close()
  })

  it('marks the stream open on an event that this build does not know, and passes it to no handler', async () => {
    const store = createBrowserStore()
    const onFrame = vi.fn()
    const onPick = vi.fn()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame,
      onPick,
    }, store)
    await tick()
    channel.at(0).message(create(BrowserEventSchema, {}))
    expect(store.connection('b1')).toBe('open')
    expect(store.state('b1')).toBeUndefined()
    expect(onFrame).not.toHaveBeenCalled()
    expect(onPick).not.toHaveBeenCalled()
    handle.close()
  })

  it('cancels its stream once when closed twice', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    handle.close()
    handle.close()
    expect(channel.at(0).cancel).toHaveBeenCalledOnce()
    expect(store.connection('b1')).toBe('idle')
  })

  it('marks the tab idle and never reconnects when cancelling the stream throws', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    channel.at(0).cancel.mockImplementation(() => {
      throw new Error('The channel is gone.')
    })
    expect(() => handle.close()).not.toThrow()
    expect(store.connection('b1')).toBe('idle')
    await tick(60_000)
    expect(channel.streams).toHaveLength(1)
  })

  // A pane that remounts opens its new stream before Solid disposes the old
  // one; the old close must not mark the new stream idle.
  it('leaves the connection of a newer stream of the tab when it closes', async () => {
    const store = createBrowserStore()
    const older = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    const newer = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    channel.at(1).message(stateEvent())
    older.close()
    expect(store.connection('b1')).toBe('open')
    channel.at(0).error(new Error('cancelled'))
    await tick()
    expect(store.connection('b1')).toBe('open')
    newer.close()
    expect(store.connection('b1')).toBe('idle')
  })

  it('keeps the state after close, for the tab strip to read', async () => {
    const store = createBrowserStore()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
    }, store)
    await tick()
    channel.at(0).message(stateEvent())
    handle.close()
    expect(store.state('b1')?.status).toBe(BrowserSessionStatus.READY)
  })

  it('assigns one monotonic attemptId per stream attempt across reconnects and streams', async () => {
    const firstFrames: BrowserFrameDelivery[] = []
    const first = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: delivery => firstFrames.push(delivery),
    }, createBrowserStore())
    await tick()
    channel.at(0).message(frameEvent(1n))
    channel.at(0).message(frameEvent(2n))

    expect(firstFrames).toHaveLength(2)
    expect(typeof firstFrames[0]!.attemptId).toBe('number')
    expect(firstFrames[0]!.attemptId).toBeGreaterThan(0)
    expect(firstFrames[1]!.attemptId).toBe(firstFrames[0]!.attemptId)

    channel.at(0).error(new Error('gone'))
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    channel.at(1).message(frameEvent(1n))

    expect(firstFrames).toHaveLength(3)
    expect(firstFrames[2]!.attemptId).toBeGreaterThan(firstFrames[1]!.attemptId)
    first.close()

    const secondFrames: BrowserFrameDelivery[] = []
    const second = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: delivery => secondFrames.push(delivery),
    }, createBrowserStore())
    await tick()
    channel.at(2).message(frameEvent(1n))

    expect(secondFrames).toHaveLength(1)
    expect(secondFrames[0]!.attemptId).toBeGreaterThan(firstFrames[2]!.attemptId)
    second.close()
  })

  it('sends the report of the decoder without the view and the configuration', async () => {
    const mediaDecoder = decoder()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => mediaDecoder,
    }, createBrowserStore())
    await tick()
    const feedback = { lastDecodedSeq: 7n, decodeQueueDepth: 1, requestKeyframe: false }
    handle.sendFeedback(feedback, mediaDecoder.openPort.mock.calls[0]![0])
    expect(channel.at(0).send).toHaveBeenCalledExactlyOnceWith({ tabId: 'b1', feedback })
    handle.close()
  })

  it('drops the report of a decoder whose stream ended', async () => {
    const mediaDecoder = decoder()
    const handle = openBrowserStream('w-1', 'b1', VIEW, {
      onFrame: vi.fn(),
      mediaDecoder: () => mediaDecoder,
    }, createBrowserStore())
    await tick()
    const report = () => handle.sendFeedback({ lastDecodedSeq: 7n, decodeQueueDepth: 0, requestKeyframe: false }, mediaDecoder.openPort.mock.calls[0]![0])
    channel.at(0).error(new Error('gone'))
    await tick()
    report()
    await tick(WORKER_STREAM_RECONNECT_BACKOFF.initialMs)
    report()
    expect(channel.at(0).send).not.toHaveBeenCalled()
    expect(channel.at(1).send).not.toHaveBeenCalled()
    expect(channel.at(1).request.feedback).toBeUndefined()
    handle.close()
  })

  describe('when the Hub refuses the media connection', () => {
    const refusal = { code: 1008, reason: CLOSE_REASON_TOO_MANY_CONNECTIONS }
    const refuse = () => {
      fixture.fatalCloseInfo.mockImplementation(channelClass => channelClass === ChannelClass.MEDIA ? refusal : null)
      channel.channel.getOrOpenChannel.mockRejectedValue(fatalCloseError(refusal))
    }

    it('stops after one attempt, and states what the user can do', async () => {
      refuse()
      const store = createBrowserStore()
      const handle = openBrowserStream('w-1', 'b1', VIEW, { onFrame: vi.fn() }, store)
      await tick()
      expect(store.connection('b1')).toBe('refused')
      expect(store.connectionError('b1')).toBe(fatalCloseMessage(refusal))
      await tick(WORKER_STREAM_RECONNECT_BACKOFF.maxMs * 3)
      expect(channel.channel.getOrOpenChannel).toHaveBeenCalledOnce()
      handle.close()
      expect(store.connection('b1')).toBe('idle')
    })

    it('stops when the refusal ends a stream that was open', async () => {
      const store = createBrowserStore()
      const handle = openBrowserStream('w-1', 'b1', VIEW, { onFrame: vi.fn() }, store)
      await tick()
      channel.at(0).message(stateEvent())
      refuse()
      channel.at(0).error(new Error('The channel closed.'))
      await tick(WORKER_STREAM_RECONNECT_BACKOFF.maxMs * 3)
      expect(store.connection('b1')).toBe('refused')
      expect(store.connectionError('b1')).toBe(fatalCloseMessage(refusal))
      expect(channel.streams).toHaveLength(1)
      expect(channel.channel.getOrOpenChannel).toHaveBeenCalledOnce()
      handle.close()
    })
  })
})
