import type { MediaDecoderClientOptions, MediaDecoderConsumed, MediaDecoderError, MediaDecoderFrameCleared, MediaDecoderStats, MediaDecoderWorkerHandlers } from './mediaDecoderClient'
import type { MediaPortMessage } from './mediaDecoderEndpoint'
import type { FakeMediaRuntimeHarness, FakeMediaRuntimeOptions } from '~/test-support/mediaMocks'
import { create, toBinary } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MediaCodec, MediaPacketSchema, StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'
import { settle } from '~/test-support/async'
import { ANNEX_B_START_CODE, createFakeMediaRuntime, FakeOffscreenCanvas } from '~/test-support/mediaMocks'
import { MediaDecoderClient } from './mediaDecoderClient'
import { createInProcessMediaDecoderHost } from './mediaDecoderInProcess'

/** The parameter sets of a keyframe as each encoder of the companion sends them: in Annex B form. */
const PARAMETER_SETS = Uint8Array.of(...ANNEX_B_START_CODE, 0x67, 0x64, 0x00, 0x28)

interface VideoPacketFields {
  seq: bigint
  codec?: MediaCodec
  keyframe?: boolean
  sessionGeneration?: bigint
  width?: number
  height?: number
  data?: Uint8Array
}

/** A video packet in the form of the companion: only a keyframe of H.264 or HEVC has a `codec_config`. */
function videoPacket(fields: VideoPacketFields): Uint8Array {
  const codec = fields.codec ?? MediaCodec.H264
  const keyframe = fields.keyframe ?? true
  const hasParameterSets = keyframe && codec !== MediaCodec.JPEG && codec !== MediaCodec.AV1
  return toBinary(MediaPacketSchema, create(MediaPacketSchema, {
    packet: {
      case: 'video',
      value: {
        seq: fields.seq,
        codec,
        keyframe,
        encodedWidth: fields.width ?? 1280,
        encodedHeight: fields.height ?? 720,
        sessionGeneration: fields.sessionGeneration ?? 1n,
        data: fields.data ?? Uint8Array.of(...ANNEX_B_START_CODE, 0x65, 0x88),
        codecConfig: hasParameterSets ? PARAMETER_SETS : new Uint8Array(0),
      },
    },
  }))
}

interface StillPatchFields {
  seq: bigint
  baseVideoSeq?: bigint
  x?: number
  y?: number
  width?: number
  height?: number
  frameWidth?: number
  frameHeight?: number
  sessionGeneration?: bigint
  image?: Uint8Array
  format?: StillImageFormat
}

function stillPatchPacket(fields: StillPatchFields): Uint8Array {
  return toBinary(MediaPacketSchema, create(MediaPacketSchema, {
    packet: {
      case: 'stillPatch',
      value: {
        seq: fields.seq,
        baseVideoSeq: fields.baseVideoSeq ?? 0n,
        format: fields.format ?? StillImageFormat.PNG,
        x: fields.x ?? 0,
        y: fields.y ?? 0,
        width: fields.width ?? 1280,
        height: fields.height ?? 720,
        frameWidth: fields.frameWidth ?? 1280,
        frameHeight: fields.frameHeight ?? 720,
        sessionGeneration: fields.sessionGeneration ?? 1n,
        image: fields.image ?? Uint8Array.of(9, 8, 7, 6),
      },
    },
  }))
}

interface DecoderFixture {
  media: FakeMediaRuntimeHarness
  client: MediaDecoderClient
  canvas: FakeOffscreenCanvas
  drawn: MediaDecoderStats[]
  consumed: MediaDecoderConsumed[]
  errors: MediaDecoderError[]
  cleared: MediaDecoderFrameCleared[]
  keyframeRequests: number[]
  respawns: number[]
  /** Open a stream on a new port, and return the function that posts to it. */
  openStream: (options?: { keepPictureAtEnd?: boolean }) => (message: MediaPortMessage) => void
}

describe('the media decoder', () => {
  const cleanups: Array<() => void> = []

  afterEach(() => {
    for (const cleanup of cleanups.splice(0))
      cleanup()
  })

  function openDecoder(options: FakeMediaRuntimeOptions = {}, clientOptions: MediaDecoderClientOptions = {}): DecoderFixture {
    const media = createFakeMediaRuntime(options)
    const host = createInProcessMediaDecoderHost({ runtime: media.runtime })
    const fixture = {
      media,
      canvas: new FakeOffscreenCanvas(),
      drawn: [] as MediaDecoderStats[],
      consumed: [] as MediaDecoderConsumed[],
      errors: [] as MediaDecoderError[],
      cleared: [] as MediaDecoderFrameCleared[],
      keyframeRequests: [] as number[],
      respawns: [] as number[],
    }
    const client = new MediaDecoderClient({
      spawn: host.spawn,
      onStats: event => fixture.drawn.push(event),
      onConsumed: event => fixture.consumed.push(event),
      onError: event => fixture.errors.push(event),
      onFrameCleared: event => fixture.cleared.push(event),
      onNeedKeyframe: event => fixture.keyframeRequests.push(event.streamEpoch),
      onRespawn: key => fixture.respawns.push(key),
      ...clientOptions,
    })
    client.attachOffscreenCanvas(fixture.canvas as unknown as OffscreenCanvas)
    cleanups.push(() => client.dispose())
    return {
      ...fixture,
      client,
      openStream: (streamOptions) => {
        const { port1, port2 } = new MessageChannel()
        cleanups.push(() => port1.close())
        client.attachMediaPort(port2, streamOptions)
        return message => port1.postMessage(message)
      },
    }
  }

  const packet = (packetBytes: Uint8Array, streamEpoch = 1): MediaPortMessage => ({ type: 'packet', streamEpoch, packetBytes })
  const consumedSeqs = (fixture: DecoderFixture) => fixture.consumed.map(({ lastDecodedSeq }) => lastDecodedSeq)
  const drawnSeqs = (fixture: DecoderFixture) => fixture.drawn.map(({ lastDecodedSeq }) => lastDecodedSeq)
  const drawnSources = (fixture: DecoderFixture) => fixture.canvas.ctx.drawCalls.map(({ source }) => source)

  describe('video', () => {
    it.each([
      ['H.264', MediaCodec.H264, 'avc1.640028'],
      ['HEVC', MediaCodec.HEVC_444, 'hvc1.4.10.L120.90'],
      ['AV1', MediaCodec.AV1, 'av01.0.04M.08'],
    ])('decodes a group of %s pictures with one decoder that gets no description', async (_name, codec, codecString) => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      for (let seq = 1n; seq <= 6n; seq++)
        post(packet(videoPacket({ seq, codec, keyframe: seq === 1n })))

      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 2n, 3n, 4n, 5n, 6n]))
      expect(fixture.media.configuredConfigs).toEqual([{
        codec: codecString,
        hardwareAcceleration: 'prefer-hardware',
        optimizeForLatency: true,
        codedWidth: 1280,
        codedHeight: 720,
      }])
      expect(fixture.media.decodedChunks).toHaveLength(6)
      expect(fixture.errors).toEqual([])
      expect(fixture.keyframeRequests).toEqual([])
      fixture.media.assertAllClosed()
    })

    it('keeps the decoder when a keyframe changes the size of the picture', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      post(packet(videoPacket({ seq: 2n, width: 640, height: 400 })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 2n]))
      expect(fixture.media.configuredConfigs).toHaveLength(1)
      expect(fixture.media.closedDecoders).toBe(0)
    })

    it('returns the credit when the decoder takes a frame, although it holds 8 pictures back', async () => {
      // A sender that keeps at most two frames without an acknowledgement.
      let sent = 0n
      let post = (_message: MediaPortMessage) => {}
      const send = (acknowledged: bigint) => {
        while (sent < 20n && sent - acknowledged < 2n) {
          sent++
          post(packet(videoPacket({ seq: sent, keyframe: sent === 1n })))
        }
      }
      const fixture = openDecoder({ heldOutputs: 8 }, { onConsumed: ({ lastDecodedSeq }) => send(lastDecodedSeq) })
      post = fixture.openStream()
      send(0n)
      await vi.waitFor(() => expect(fixture.drawn).toHaveLength(12))
      expect(sent).toBe(20n)
      expect(drawnSeqs(fixture).at(-1)).toBe(12n)
    })

    it('reports no picture that the decoder holds as part of its queue', async () => {
      const fixture = openDecoder({ heldOutputs: 8 })
      const post = fixture.openStream()
      for (let seq = 1n; seq <= 4n; seq++)
        post(packet(videoPacket({ seq, keyframe: seq === 1n })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(4n))
      expect(fixture.consumed.at(-1)).toMatchObject({ decodeQueueDepth: 0, streamEpoch: 1 })
      expect(fixture.drawn).toEqual([])
    })

    it('draws no picture of the video after a newer still patch, and keeps the patch', async () => {
      const fixture = openDecoder({ heldOutputs: 2 })
      const post = fixture.openStream()
      for (let seq = 1n; seq <= 3n; seq++)
        post(packet(videoPacket({ seq, keyframe: seq === 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(stillPatchPacket({ seq: 4n, baseVideoSeq: 3n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 4n]))
      post(packet(videoPacket({ seq: 5n, keyframe: false })))
      post(packet(videoPacket({ seq: 6n, keyframe: false })))
      post(packet(videoPacket({ seq: 7n, keyframe: false })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 4n, 5n]))
      expect(fixture.drawn.map(({ still }) => still)).toEqual([false, true, false])
      fixture.media.assertAllClosed()
    })
  })

  describe('a frame that it does not draw', () => {
    it('drops the deltas before the first keyframe, returns their credit, and asks for one keyframe', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n, keyframe: false })))
      post(packet(videoPacket({ seq: 2n, keyframe: false })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n, 2n]))
      expect(fixture.keyframeRequests).toEqual([1])
      expect(fixture.media.configuredConfigs).toEqual([])

      post(packet(videoPacket({ seq: 3n })))
      post(packet(videoPacket({ seq: 4n, keyframe: false })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([3n, 4n]))
      expect(fixture.keyframeRequests).toEqual([1])
    })

    it('asks for a keyframe when a delta uses another codec than its decoder', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(videoPacket({ seq: 2n, codec: MediaCodec.AV1, keyframe: false })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(2n))
      expect(fixture.keyframeRequests).toEqual([1])
      expect(fixture.media.configuredConfigs).toHaveLength(1)
    })

    it('returns the credit of a frame without data, and asks for a keyframe only for a dependent codec', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n, codec: MediaCodec.JPEG, data: new Uint8Array(0) })))
      post(packet(stillPatchPacket({ seq: 2n, image: new Uint8Array(0) })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n, 2n]))
      expect(fixture.keyframeRequests).toEqual([])

      post(packet(videoPacket({ seq: 3n, data: new Uint8Array(0) })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n, 2n, 3n]))
      expect(fixture.keyframeRequests).toEqual([1])
    })

    it('returns the credit of an older generation without a request for a keyframe', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post({ type: 'clearFrame', minGeneration: 2n })
      post(packet(videoPacket({ seq: 1n, sessionGeneration: 1n, keyframe: false })))
      post(packet(stillPatchPacket({ seq: 2n, sessionGeneration: 1n })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n, 2n]))
      expect(fixture.keyframeRequests).toEqual([])
      expect(fixture.drawn).toEqual([])
    })

    it('returns the credit of images whose decode a clear discards', async () => {
      const fixture = openDecoder({ deferBitmaps: true })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n, codec: MediaCodec.JPEG })))
      post(packet(videoPacket({ seq: 2n, codec: MediaCodec.JPEG })))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(1))
      fixture.client.clearFrame()
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([2n]))

      // The next image starts at once, and the discarded decode draws nothing.
      post(packet(videoPacket({ seq: 3n, codec: MediaCodec.JPEG })))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(2))
      fixture.media.flushPendingBitmaps()
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([2n, 3n]))
      expect(drawnSeqs(fixture)).toEqual([3n])
      fixture.media.assertAllClosed()
    })

    it('returns the credit of an image that does not decode, and draws the next one', async () => {
      const fixture = openDecoder({ deferBitmaps: true })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n, codec: MediaCodec.JPEG })))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(1))
      fixture.media.failPendingBitmaps()
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n]))
      expect(fixture.errors).toHaveLength(1)
      expect(fixture.errors[0]).toMatchObject({ recoverable: true, streamEpoch: 1 })
      expect(fixture.errors[0]).not.toHaveProperty('codec')
      expect(fixture.keyframeRequests).toEqual([])

      post(packet(videoPacket({ seq: 2n, codec: MediaCodec.JPEG })))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(2))
      fixture.media.flushPendingBitmaps()
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([2n]))
    })

    it('decodes only the newest waiting image, and returns the credit of the ones that it skips', async () => {
      const fixture = openDecoder({ deferBitmaps: true })
      const post = fixture.openStream()
      for (let seq = 1n; seq <= 5n; seq++)
        post(packet(videoPacket({ seq, codec: MediaCodec.JPEG })))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(1))
      await settle()
      // The sender counts an acknowledgement for every earlier frame also, so
      // no credit returns while the first image still decodes.
      expect(fixture.consumed).toEqual([])
      fixture.media.flushPendingBitmaps()
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(2))
      fixture.media.flushPendingBitmaps()
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([4n, 5n]))
      expect(drawnSeqs(fixture)).toEqual([1n, 5n])
      expect(fixture.media.imageDecodes).toBe(2)
      fixture.media.assertAllClosed()
    })

    it('keeps a new keyframe visible when an earlier image finishes decoding', async () => {
      const fixture = openDecoder({ deferBitmaps: true })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 7n, codec: MediaCodec.JPEG })))
      post(packet(videoPacket({ seq: 8n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([8n]))
      fixture.media.flushPendingBitmaps()
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([8n]))
      expect(drawnSources(fixture)).toEqual(fixture.media.videoFrames)
      fixture.media.assertAllClosed()
    })
  })

  describe('a decoding failure', () => {
    it('states the codec once, returns the credit, and takes the next keyframe of the same stream', async () => {
      const fixture = openDecoder({ heldOutputs: 8 })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      post(packet(videoPacket({ seq: 2n, keyframe: false })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(2n))
      fixture.media.failDecoder('The GPU reset.')
      post(packet(videoPacket({ seq: 3n, keyframe: false })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(3n))
      expect(fixture.errors).toEqual([{
        type: 'error',
        message: 'video decode failed: The GPU reset.',
        recoverable: true,
        codec: MediaCodec.H264,
        streamEpoch: 1,
      }])
      // The report of the failure carries the request for a keyframe.
      expect(fixture.keyframeRequests).toEqual([])

      post(packet(videoPacket({ seq: 4n })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(4n))
      expect(fixture.media.configuredConfigs).toHaveLength(2)
    })

    it('closes the decoder and reports the codec when the configuration throws', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      const configure = vi.spyOn(fixture.media.runtime.VideoDecoder!.prototype, 'configure').mockImplementation(() => {
        throw new TypeError('The configuration is not valid.')
      })
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n]))
      expect(fixture.errors).toMatchObject([{ codec: MediaCodec.H264, recoverable: true }])
      expect(fixture.media.closedDecoders).toBe(1)
      expect(fixture.respawns).toEqual([])
      configure.mockRestore()
    })

    it('reports that another try cannot help when the worker has no WebCodecs', async () => {
      const fixture = openDecoder()
      delete fixture.media.runtime.VideoDecoder
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n]))
      expect(fixture.errors).toMatchObject([{ codec: MediaCodec.H264, recoverable: false }])
    })

    it('asks for a keyframe after a packet that it cannot read', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(Uint8Array.of(0xFF, 0xFF, 0xFF)))
      post(packet(videoPacket({ seq: 3n, keyframe: false })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(3n))
      expect(fixture.keyframeRequests).toEqual([1])
      expect(fixture.media.decodedChunks).toHaveLength(1)
    })
  })

  describe('still patches', () => {
    it('draws a patch at its place in the picture', async () => {
      const fixture = openDecoder({ bitmapWidth: 200, bitmapHeight: 100 })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(stillPatchPacket({ seq: 2n, baseVideoSeq: 1n, x: 10, y: 20, width: 200, height: 100 })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 2n]))
      expect(fixture.canvas.ctx.drawCalls[1]).toMatchObject({ dx: 10, dy: 20, dw: 200, dh: 100 })
      expect(fixture.drawn.map(({ videoSeq }) => videoSeq)).toEqual([1n, 1n])
      fixture.media.assertAllClosed()
    })

    it.each([
      ['another size', { frameWidth: 2560, frameHeight: 1600, baseVideoSeq: 1n }],
      ['a base that is not on the canvas', { baseVideoSeq: 2n }],
    ])('leaves the picture as it is for a partial patch of %s', async (_name, fields) => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(stillPatchPacket({ seq: 3n, x: 5, y: 5, width: 20, height: 20, ...fields })))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(3n))
      expect(fixture.canvas).toMatchObject({ width: 1280, height: 720 })
      expect(drawnSeqs(fixture)).toEqual([1n])
      fixture.media.assertAllClosed()
    })

    // The companion sends a JPEG when the PNG of a photo is too large.
    it.each([
      [StillImageFormat.PNG, 'image/png'],
      [StillImageFormat.JPEG, 'image/jpeg'],
    ])('draws a patch in the format %s as %s', async (format, type) => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(stillPatchPacket({ seq: 2n, baseVideoSeq: 1n, format })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 2n]))
      expect(fixture.media.imageTypes).toEqual([type])
      fixture.media.assertAllClosed()
    })

    it('draws a patch of the whole picture without its base, and reports that base', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(stillPatchPacket({ seq: 9n, baseVideoSeq: 8n, width: 2560, height: 1600, frameWidth: 2560, frameHeight: 1600 })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([9n]))
      expect(fixture.canvas).toMatchObject({ width: 2560, height: 1600 })
      expect(fixture.drawn[0]).toMatchObject({ videoSeq: 8n, still: true })
    })
  })

  describe('a clear', () => {
    it('removes the picture from the screen and frees the pixels', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(fixture.canvas.ctx.showsPicture).toBe(true))
      post({ type: 'clearFrame', minGeneration: 2n })
      await vi.waitFor(() => expect(fixture.cleared).toHaveLength(1))
      expect(fixture.canvas.ctx.showsPicture).toBe(false)
      expect(fixture.canvas).toMatchObject({ width: 1, height: 1 })
    })

    it('rejects each older generation and each ended stream, and draws the resumed stream', async () => {
      const fixture = openDecoder({ deferBitmaps: true })
      const post = fixture.openStream()
      const jpeg = (seq: bigint, sessionGeneration: bigint) => packet(videoPacket({ seq, codec: MediaCodec.JPEG, sessionGeneration }))
      post(jpeg(10n, 1n))
      post({ type: 'clearFrame', minGeneration: 2n })
      post(jpeg(11n, 1n))
      post(jpeg(12n, 2n))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(2))
      fixture.media.flushPendingBitmaps()
      await vi.waitFor(() => expect(fixture.drawn).toHaveLength(1))
      expect(fixture.cleared).toEqual([{ type: 'frameCleared', minGeneration: 2n, minStreamEpoch: 0 }])
      expect(fixture.drawn[0]).toMatchObject({ lastDecodedSeq: 12n, sessionGeneration: 2n, streamEpoch: 1 })

      // The end of the stream: no frame of epoch 1 may draw again.
      post({ type: 'clearFrame', minStreamEpoch: 2 })
      post(jpeg(13n, 3n))
      await vi.waitFor(() => expect(fixture.cleared).toHaveLength(2))
      await settle()
      expect(fixture.media.imageDecodes).toBe(2)
      expect(fixture.drawn).toHaveLength(1)
      expect(fixture.canvas.ctx.showsPicture).toBe(false)
      fixture.media.assertAllClosed()
    })

    it('keeps the picture at the end of a stream when the viewport shows it as a preview', async () => {
      const fixture = openDecoder({ deferBitmaps: true })
      const post = fixture.openStream({ keepPictureAtEnd: true })
      post(packet(videoPacket({ seq: 1n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      post(packet(videoPacket({ seq: 2n, codec: MediaCodec.JPEG })))
      await vi.waitFor(() => expect(fixture.media.imageDecodes).toBe(1))
      post({ type: 'clearFrame', minStreamEpoch: 2 })
      post(packet(videoPacket({ seq: 3n })))
      await vi.waitFor(() => expect(fixture.media.closedDecoders).toBe(1))
      fixture.media.flushPendingBitmaps()
      await settle()
      expect(fixture.canvas.ctx.showsPicture).toBe(true)
      expect(drawnSeqs(fixture)).toEqual([1n])
      expect(fixture.cleared).toEqual([])

      // Only the end of a stream keeps the picture. A generation clears it.
      const next = fixture.openStream({ keepPictureAtEnd: true })
      next({ type: 'clearFrame', minGeneration: 2n })
      await vi.waitFor(() => expect(fixture.cleared).toHaveLength(1))
      expect(fixture.canvas.ctx.showsPicture).toBe(false)
    })
  })

  describe('a clear up to a sequence', () => {
    it('removes the picture, draws no pending one up to the sequence, and draws the later ones without a keyframe', async () => {
      const fixture = openDecoder({ heldOutputs: 1 })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n })))
      post(packet(videoPacket({ seq: 2n, keyframe: false })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n]))
      fixture.client.clearThrough(2n)
      await vi.waitFor(() => expect(fixture.canvas.ctx.showsPicture).toBe(false))

      post(packet(videoPacket({ seq: 3n, keyframe: false })))
      post(packet(videoPacket({ seq: 4n, keyframe: false })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([1n, 3n]))
      expect(fixture.canvas.ctx.showsPicture).toBe(true)
      expect(fixture.keyframeRequests).toEqual([])
      expect(consumedSeqs(fixture).at(-1)).toBe(4n)
    })

    it('keeps a newer picture that is on the canvas', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 2n })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([2n]))
      fixture.client.clearThrough(1n)
      post(packet(videoPacket({ seq: 3n, keyframe: false })))
      await vi.waitFor(() => expect(drawnSeqs(fixture)).toEqual([2n, 3n]))
      expect(fixture.canvas.ctx.clearCalls).toEqual([])
    })

    it('removes the preview of the stream before, although the new stream drew nothing', async () => {
      const fixture = openDecoder()
      fixture.openStream({ keepPictureAtEnd: true })(packet(videoPacket({ seq: 5n })))
      await vi.waitFor(() => expect(fixture.canvas.ctx.showsPicture).toBe(true))
      fixture.openStream({ keepPictureAtEnd: true })
      fixture.client.clearThrough(0n)
      await vi.waitFor(() => expect(fixture.canvas.ctx.showsPicture).toBe(false))
    })
  })

  describe('a new stream', () => {
    it('reports the sequence of the current stream after a reconnect', async () => {
      const fixture = openDecoder()
      fixture.openStream()(packet(videoPacket({ seq: 12n })))
      await vi.waitFor(() => expect(fixture.drawn).toHaveLength(1))
      fixture.openStream()(packet(videoPacket({ seq: 1n }), 2))
      await vi.waitFor(() => expect(fixture.drawn).toHaveLength(2))
      expect(fixture.drawn.map(({ streamEpoch, lastDecodedSeq }) => [streamEpoch, lastDecodedSeq])).toEqual([[1, 12n], [2, 1n]])
      expect(fixture.consumed.map(({ streamEpoch, lastDecodedSeq }) => [streamEpoch, lastDecodedSeq])).toEqual([[1, 12n], [2, 1n]])
      fixture.media.assertAllClosed()
    })

    it('draws the lower generation of a Worker that started again', async () => {
      const fixture = openDecoder()
      fixture.openStream()
      fixture.client.clearFrame({ minGeneration: 12n, minStreamEpoch: 2 })
      const post = fixture.openStream()
      post(packet(videoPacket({ seq: 1n, sessionGeneration: 4n }), 2))
      await vi.waitFor(() => expect(fixture.drawn).toHaveLength(1))
      expect(fixture.drawn[0]).toMatchObject({ sessionGeneration: 4n, streamEpoch: 2 })

      // The stream still rejects a generation that its own clear ended.
      post({ type: 'clearFrame', minGeneration: 5n })
      post(packet(videoPacket({ seq: 2n, sessionGeneration: 4n }), 2))
      await vi.waitFor(() => expect(consumedSeqs(fixture).at(-1)).toBe(2n))
      expect(fixture.drawn).toHaveLength(1)
      expect(fixture.canvas.ctx.showsPicture).toBe(false)
    })

    it('honors a clear that arrives on the new port before the first packet', async () => {
      const fixture = openDecoder()
      const post = fixture.openStream()
      post({ type: 'clearFrame', minGeneration: 3n })
      post(packet(videoPacket({ seq: 1n, sessionGeneration: 2n })))
      await vi.waitFor(() => expect(consumedSeqs(fixture)).toEqual([1n]))
      expect(fixture.drawn).toEqual([])
    })
  })
})

describe('MediaDecoderClient', () => {
  it('asks for a new canvas after a worker failure, because a canvas moves to a worker only once', async () => {
    const media = createFakeMediaRuntime()
    const host = createInProcessMediaDecoderHost({ runtime: media.runtime })
    const respawns: number[] = []
    const client = new MediaDecoderClient({ spawn: host.spawn, onRespawn: key => respawns.push(key) })
    try {
      client.attachOffscreenCanvas(new FakeOffscreenCanvas() as unknown as OffscreenCanvas)
      host.simulateCrash('GPU process crashed')
      expect(respawns).toEqual([2])
    }
    finally {
      client.dispose()
    }
  })

  /** A client whose workers the test ends by hand, with a viewport that attaches each new canvas. */
  function clientOfFailingWorkers() {
    const workers: MediaDecoderWorkerHandlers[] = []
    const attached: boolean[] = []
    const attachTo = (client: MediaDecoderClient) => {
      attached.push(client.attachOffscreenCanvas(new FakeOffscreenCanvas() as unknown as OffscreenCanvas))
    }
    const client: MediaDecoderClient = new MediaDecoderClient({
      spawn: () => ({
        postMessage: () => {},
        connect: handlers => workers.push(handlers),
        terminate: () => {},
      }),
      onRespawn: () => attachTo(client),
    })
    attachTo(client)
    return { client, workers, attached }
  }

  const DRAWN = {
    type: 'stats',
    lastDecodedSeq: 1n,
    videoSeq: 1n,
    decodeQueueDepth: 0,
    codec: MediaCodec.JPEG,
    still: false,
    width: 1,
    height: 1,
    sessionGeneration: 1n,
    streamEpoch: 1,
  } as const

  it('starts at most 3 workers in a row that draw nothing, and then leaves the canvas to the page', () => {
    const { client, workers, attached } = clientOfFailingWorkers()
    for (let failed = 0; failed < workers.length && failed < 10; failed++)
      workers[failed]!.failure('The worker script did not load.')
    expect(workers).toHaveLength(3)
    // The last canvas stays with the page, and no stream gets a port.
    expect(attached).toEqual([true, true, true, false])
    const { port1, port2 } = new MessageChannel()
    expect(client.attachMediaPort(port2)).toBe(false)
    port1.close()
  })

  it('counts the failures again after a worker draws a picture', () => {
    const { workers } = clientOfFailingWorkers()
    workers[0]!.failure('lost')
    workers[1]!.failure('lost')
    workers[2]!.message(DRAWN)
    workers[2]!.failure('lost')
    workers[3]!.failure('lost')
    expect(workers).toHaveLength(5)
  })

  it('keeps the canvas with the page when the worker cannot start', () => {
    const client = new MediaDecoderClient({
      spawn: () => {
        throw new DOMException('Blocked by the content security policy.', 'SecurityError')
      },
    })
    const transferControlToOffscreen = vi.fn()
    expect(() => client.attachCanvas({ transferControlToOffscreen } as unknown as HTMLCanvasElement)).toThrow('Blocked')
    expect(transferControlToOffscreen).not.toHaveBeenCalled()
  })
})
