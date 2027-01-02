import type { MediaDecoderStats } from './mediaDecoderClient'
import type { MediaPortMessage } from './mediaDecoderEndpoint'
import type { MediaDecoderFeedback, OffscreenDecoderHostOptions } from './offscreenDecoderHost'
import type { FakeMediaRuntimeOptions, OffscreenDecoderFixture } from '~/test-support/mediaMocks'
import { create, toBinary } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MediaCodec, MediaPacketSchema, StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'
import { settle } from '~/test-support/async'
import { ANNEX_B_START_CODE, inProcessDecoderClientModule, installOffscreenDecoder } from '~/test-support/mediaMocks'
import { createOffscreenDecoderHost } from './offscreenDecoderHost'

vi.mock('./mediaDecoderClient', async importOriginal => inProcessDecoderClientModule(await importOriginal()))

function videoMessage(streamEpoch: number, seq: bigint, keyframe: boolean, codec = MediaCodec.H264): MediaPortMessage {
  return {
    type: 'packet',
    streamEpoch,
    packetBytes: toBinary(MediaPacketSchema, create(MediaPacketSchema, {
      packet: {
        case: 'video',
        value: { seq, keyframe, codec, encodedWidth: 640, encodedHeight: 400, data: Uint8Array.of(...ANNEX_B_START_CODE, 0x65) },
      },
    })),
  }
}

function patchMessage(streamEpoch: number, seq: bigint): MediaPortMessage {
  return {
    type: 'packet',
    streamEpoch,
    packetBytes: toBinary(MediaPacketSchema, create(MediaPacketSchema, {
      packet: { case: 'stillPatch', value: { seq, format: StillImageFormat.PNG, image: Uint8Array.of(1) } },
    })),
  }
}

describe('createOffscreenDecoderHost', () => {
  const cleanups: Array<() => void> = []

  afterEach(() => {
    for (const cleanup of cleanups.splice(0).reverse())
      cleanup()
    vi.unstubAllGlobals()
  })

  function openHost(options: FakeMediaRuntimeOptions = {}, hostOptions: Partial<OffscreenDecoderHostOptions> = {}) {
    const decoder: OffscreenDecoderFixture = installOffscreenDecoder(options)
    cleanups.push(decoder.restore)
    const feedback: MediaDecoderFeedback[] = []
    const drawn: MediaDecoderStats[] = []
    const restarts: number[] = []
    const host = createOffscreenDecoderHost({
      onFeedback: report => feedback.push(report),
      onDrawn: stats => drawn.push(stats),
      onRestart: (canvasKey) => {
        restarts.push(canvasKey)
        host.mountCanvas(document.createElement('canvas'))
      },
      ...hostOptions,
    })
    cleanups.push(() => host.dispose())
    host.mountCanvas(document.createElement('canvas'))
    const openStream = (epoch: number) => {
      const port = host.openPort(epoch)
      if (port === undefined)
        return undefined
      cleanups.push(() => port.close())
      return (message: MediaPortMessage) => port.postMessage(message)
    }
    const requests = () => feedback.filter(({ requestKeyframe }) => requestKeyframe)
    return { ...decoder, host, feedback, drawn, restarts, openStream, requests }
  }

  it('starts no worker and keeps the canvas with the page until the first stream opens', () => {
    const { host, worker, canvases, openStream } = openHost()
    const spawn = vi.spyOn(worker, 'spawn')
    expect(host.ownsCanvas()).toBe(false)
    expect(spawn).not.toHaveBeenCalled()

    expect(openStream(1)).toBeDefined()
    expect(openStream(2)).toBeDefined()
    expect(spawn).toHaveBeenCalledOnce()
    expect(canvases).toHaveLength(1)
    expect(host.ownsCanvas()).toBe(true)
    expect(host.decodesStream(1)).toBe(false)
    expect(host.decodesStream(2)).toBe(true)
  })

  it('leaves the stream to the page in a browser without an offscreen canvas', () => {
    const { host, openStream } = openHost()
    vi.stubGlobal('OffscreenCanvas', undefined)
    expect(openStream(1)).toBeUndefined()
    expect(host.ownsCanvas()).toBe(false)
  })

  it('acknowledges a frame that the decoder took before it is drawn', async () => {
    const { openStream, feedback, drawn } = openHost({ heldOutputs: 4 })
    openStream(1)!(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(feedback).toEqual([
      { streamEpoch: 1, lastDecodedSeq: 1n, decodeQueueDepth: 0, requestKeyframe: false },
    ]))
    expect(drawn).toEqual([])
  })

  it('asks for a keyframe on the open stream after one failure, and keeps the codec', async () => {
    const { host, media, openStream, feedback, drawn, requests, restarts } = openHost()
    const post = openStream(1)!
    post(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(drawn).toHaveLength(1))
    media.failDecoder()
    post(videoMessage(1, 2n, false))
    post(videoMessage(1, 3n, false))
    await vi.waitFor(() => expect(feedback.at(-1)?.lastDecodedSeq).toBe(3n))
    expect(requests()).toEqual([{ streamEpoch: 1, lastDecodedSeq: 0n, decodeQueueDepth: 0, requestKeyframe: true }])
    expect(host.acceptsCodec(MediaCodec.H264)).toBe(true)

    post(videoMessage(1, 4n, true))
    await vi.waitFor(() => expect(drawn).toHaveLength(2))
    expect(requests()).toHaveLength(1)
    expect(restarts).toEqual([])
  })

  it('gives up a codec that fails twice without a picture between, and keeps the others', async () => {
    const { host, openStream, requests } = openHost({ failsCodec: codec => codec.startsWith('avc1') })
    const post = openStream(1)!
    post(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(requests()).toHaveLength(1))
    expect(host.acceptsCodec(MediaCodec.H264)).toBe(true)
    post(videoMessage(1, 2n, true))
    await vi.waitFor(() => expect(requests()).toHaveLength(2))
    expect(host.acceptsCodec(MediaCodec.H264)).toBe(false)
    expect(host.acceptsCodec(MediaCodec.AV1)).toBe(true)
    expect(host.acceptsCodec(MediaCodec.JPEG)).toBe(true)

    // The pane remembers the codec when it opens another stream.
    openStream(2)
    expect(host.acceptsCodec(MediaCodec.H264)).toBe(false)
  })

  it('counts the failures again after a picture of the codec, but not after a still patch', async () => {
    const { host, media, openStream, drawn, requests } = openHost()
    const post = openStream(1)!
    post(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(drawn).toHaveLength(1))
    media.failDecoder()
    await vi.waitFor(() => expect(requests()).toHaveLength(1))
    post(videoMessage(1, 2n, true))
    await vi.waitFor(() => expect(drawn).toHaveLength(2))
    media.failDecoder()
    await vi.waitFor(() => expect(requests()).toHaveLength(2))
    expect(host.acceptsCodec(MediaCodec.H264)).toBe(true)

    // The patch arrives while the next decoder of the codec is open.
    const { host: other, media: otherMedia, openStream: openOther, drawn: otherDrawn, requests: otherRequests } = openHost({ heldOutputs: 8 })
    const postOther = openOther(1)!
    postOther(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(otherMedia.decodedChunks).toHaveLength(1))
    otherMedia.failDecoder()
    await vi.waitFor(() => expect(otherRequests()).toHaveLength(1))
    postOther(videoMessage(1, 2n, true))
    postOther(patchMessage(1, 3n))
    await vi.waitFor(() => expect(otherDrawn.map(({ still, codec }) => [still, codec])).toEqual([[true, MediaCodec.H264]]))
    otherMedia.failDecoder()
    await vi.waitFor(() => expect(otherRequests()).toHaveLength(2))
    expect(other.acceptsCodec(MediaCodec.H264)).toBe(false)
  })

  it('gives up a codec at once when the worker can never decode it', async () => {
    const { host, media, openStream, requests } = openHost()
    delete media.runtime.VideoDecoder
    openStream(1)!(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(requests()).toHaveLength(1))
    expect(host.acceptsCodec(MediaCodec.H264)).toBe(false)
  })

  it('asks for no keyframe after an image that does not decode', async () => {
    const { media, openStream, feedback } = openHost({ deferBitmaps: true })
    openStream(1)!(videoMessage(1, 1n, true, MediaCodec.JPEG))
    await vi.waitFor(() => expect(media.imageDecodes).toBe(1))
    media.failPendingBitmaps()
    await vi.waitFor(() => expect(feedback).toEqual([
      { streamEpoch: 1, lastDecodedSeq: 1n, decodeQueueDepth: 0, requestKeyframe: false },
    ]))
  })

  it('reports nothing about a stream that another one replaced', async () => {
    const { openStream, feedback, drawn } = openHost({ heldOutputs: 0 })
    const post = openStream(1)!
    post(videoMessage(1, 1n, true))
    await vi.waitFor(() => expect(drawn).toHaveLength(1))
    openStream(2)
    feedback.length = 0
    drawn.length = 0
    post(videoMessage(1, 2n, false))
    await settle()
    expect(feedback).toEqual([])
    expect(drawn).toEqual([])
  })

  it('gives the canvas back to the page after 3 workers in a row draw nothing', () => {
    const { host, worker, restarts, openStream } = openHost()
    for (let stream = 1; stream <= 3; stream++) {
      expect(openStream(stream)).toBeDefined()
      worker.simulateCrash('The worker script did not load.')
      expect(host.ownsCanvas()).toBe(false)
    }
    expect(restarts).toEqual([2, 3, 4])
    expect(openStream(4)).toBeUndefined()
    expect(host.ownsCanvas()).toBe(false)
  })

  it('leaves the canvas with the worker after the pane is gone', () => {
    const { host, openStream } = openHost()
    openStream(1)
    host.dispose()
    // The page must not resize or clear an element that it no longer controls.
    expect(host.ownsCanvas()).toBe(true)
    expect(openStream(2)).toBeUndefined()
  })
})
