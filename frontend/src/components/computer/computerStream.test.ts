import type { ComputerEventSchema, WatchComputerRequestSchema } from '~/generated/proto/leapmux/v1/computer_pb'
import type { FakeStreamChannel } from '~/test-support/channelStreamFake'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerComputerService } from '~/generated/proto/leapmux/v1/computer_pb'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { probeMediaCodecs } from '~/lib/media/codecProbe'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { createComputerStore } from '~/stores/computer.store'
import { deferred } from '~/test-support/async'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'

type WatchComputerChannel = FakeStreamChannel<typeof WatchComputerRequestSchema, typeof ComputerEventSchema>

const fixture = vi.hoisted(() => ({
  current: undefined as WatchComputerChannel | undefined,
  registerMediaStream: vi.fn(),
  unregisterMediaStream: vi.fn(),
}))

function testChannel(): WatchComputerChannel {
  if (!fixture.current)
    throw new Error('The test requires its channel fixture.')
  return fixture.current
}

vi.mock('~/lib/media/codecProbe', () => ({
  probeMediaCodecs: vi.fn(async () => ({ videoCodecs: [MediaCodec.H264, MediaCodec.JPEG], audioCodecs: [] })),
}))

vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    fatalCloseInfo: vi.fn(() => null),
    registerMediaStream: fixture.registerMediaStream,
    unregisterMediaStream: fixture.unregisterMediaStream,
    getOrOpenMediaChannel: (workerId: string) => testChannel().channel.getOrOpenChannel(workerId),
    stream: (...args: Parameters<WatchComputerChannel['channel']['stream']>) => testChannel().channel.stream(...args),
  },
  workerComputer: { listComputerSessions: vi.fn(async () => ({ sessions: [] })) },
}))

const { openComputerStream } = await import('./computerStream')

const VIEW = { width: 800, height: 600, devicePixelRatio: 2 }

describe('openComputerStream', () => {
  let channel: WatchComputerChannel
  let close: (() => void) | undefined
  const mediaChannels: MessageChannel[] = []

  beforeEach(() => {
    vi.useFakeTimers()
    // A jitter of exactly zero, so each reconnect waits its base delay.
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    channel = fakeStreamChannel(WorkerComputerService.method.watchComputer)
    fixture.current = channel
  })

  afterEach(() => {
    close?.()
    close = undefined
    fixture.current = undefined
    fixture.registerMediaStream.mockReset()
    fixture.unregisterMediaStream.mockReset()
    for (const { port1, port2 } of mediaChannels.splice(0)) {
      port1.close()
      port2.close()
    }
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  /** Open the stream of a pane whose decoder gives each stream a new media port. */
  function open() {
    const mediaDecoder = {
      openPort: vi.fn((_streamEpoch: number) => {
        const media = new MessageChannel()
        vi.spyOn(media.port1, 'close')
        mediaChannels.push(media)
        return media.port1
      }),
      acceptsCodec: () => true,
    }
    const stream = openComputerStream('w-1', 'comp-1', { viewerId: 'viewer-1', view: VIEW, enableAudio: false }, {
      onMediaPacket: vi.fn(),
      mediaDecoder: () => mediaDecoder,
    }, createComputerStore())
    close = stream.close
    return stream
  }

  const tick = (ms = 0) => vi.advanceTimersByTimeAsync(ms)

  /** End the open stream with a failure. */
  async function endStream() {
    channel.last().error(new Error('gone'))
    await tick()
  }

  /** Wait until the next stream opens, also after more than one failure. */
  const nextStream = () => tick(WORKER_STREAM_RECONNECT_BACKOFF.maxMs)

  it('opens the stream with JPEG when the probe is slower than the channel, and adds the codecs one time', async () => {
    const probe = deferred<Awaited<ReturnType<typeof probeMediaCodecs>>>()
    vi.mocked(probeMediaCodecs).mockReturnValueOnce(probe.promise)
    open()
    await tick()
    const { request, send } = channel.at(0)
    expect(request.config?.supportedCodecs).toEqual([MediaCodec.JPEG])
    expect(send).not.toHaveBeenCalled()
    probe.resolve({ videoCodecs: [MediaCodec.H264, MediaCodec.JPEG], audioCodecs: [] })
    await tick()
    expect(send).toHaveBeenCalledExactlyOnceWith({
      tabId: 'comp-1',
      viewerId: 'viewer-1',
      config: expect.objectContaining({ supportedCodecs: [MediaCodec.H264, MediaCodec.JPEG], maxWidth: 800, maxHeight: 600 }),
    })
  })

  it('sends no second configuration when a slow probe finds only JPEG', async () => {
    const probe = deferred<Awaited<ReturnType<typeof probeMediaCodecs>>>()
    vi.mocked(probeMediaCodecs).mockReturnValueOnce(probe.promise)
    open()
    await tick()
    probe.resolve({ videoCodecs: [MediaCodec.JPEG], audioCodecs: [] })
    await tick()
    expect(channel.at(0).send).not.toHaveBeenCalled()
  })

  it('states a display that the user selects before the stream opens in one request only', async () => {
    open().selectDisplay('second')
    await tick()
    expect(channel.at(0).request.displayId).toBe('second')
    expect(channel.at(0).send).not.toHaveBeenCalled()
    // Another viewer can select a different display later, and a repeated choice would undo that.
    await endStream()
    await nextStream()
    expect(channel.at(1).request).not.toHaveProperty('displayId')
  })

  it('states a display that the user selects between two streams in the request of the next one', async () => {
    const stream = open()
    await tick()
    await endStream()
    stream.selectDisplay('second')
    await nextStream()
    expect(channel.at(0).send).not.toHaveBeenCalled()
    expect(channel.at(1).request.displayId).toBe('second')
  })

  it('states a request for a keyframe between two streams in the next one, and not again after that', async () => {
    const stream = open()
    await tick()
    await endStream()
    stream.sendFeedback({ requestKeyframe: true })
    await nextStream()
    expect(channel.at(0).send).not.toHaveBeenCalled()
    expect(channel.at(1).request.feedback).toEqual({ requestKeyframe: true })
    await endStream()
    await nextStream()
    expect(channel.at(2).request).not.toHaveProperty('feedback')
  })

  it('drops the report of a decoder whose stream ended', async () => {
    const stream = open()
    await tick()
    const [, , , endedEpoch] = fixture.registerMediaStream.mock.calls[0]!
    const report = { lastDecodedSeq: 7n, decodeQueueDepth: 0, requestKeyframe: false }
    await endStream()
    stream.sendFeedback(report, endedEpoch)
    await nextStream()
    expect(channel.at(1).request).not.toHaveProperty('feedback')
    stream.sendFeedback(report, endedEpoch)
    expect(channel.at(1).send).not.toHaveBeenCalled()
  })

  it('closes the port and cancels the stream when the registration of the port fails, and tries again', async () => {
    fixture.registerMediaStream.mockImplementationOnce(() => {
      throw new Error('The channel closed.')
    })
    open()
    await tick()
    expect(mediaChannels[0]!.port1.close).toHaveBeenCalledOnce()
    expect(channel.at(0).cancel).toHaveBeenCalledOnce()
    await nextStream()
    expect(channel.streams).toHaveLength(2)
    expect(channel.at(0).cancel).toHaveBeenCalledOnce()
    expect(channel.at(1).cancel).not.toHaveBeenCalled()
    expect(mediaChannels[1]!.port1.close).not.toHaveBeenCalled()
    // Nothing registered the port of the first stream, so there is nothing to remove.
    expect(fixture.unregisterMediaStream).not.toHaveBeenCalled()
  })
})
