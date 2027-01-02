import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AudioCodec, MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { createFakeMediaRuntime } from '~/test-support/mediaMocks'
import { hasPreservedChroma444, probeMediaCodecs, resetCodecProbeCacheForTests } from './codecProbe'
import { usesVideoDecoder, videoDecoderConfig } from './codecs'

describe('codecProbe', () => {
  beforeEach(() => {
    resetCodecProbeCacheForTests()
  })

  it('returns only JPEG when not in a secure context', async () => {
    const isConfigSupported = vi.fn().mockResolvedValue({ supported: true })
    const result = await probeMediaCodecs({
      isSecureContext: false,
      VideoDecoder: { isConfigSupported },
      AudioDecoder: { isConfigSupported },
    })

    expect(result.videoCodecs).toEqual([MediaCodec.JPEG])
    expect(result.audioCodecs).toEqual([])
    expect(isConfigSupported).not.toHaveBeenCalled()
  })

  it('returns only JPEG when VideoDecoder is unavailable', async () => {
    const result = await probeMediaCodecs({
      isSecureContext: true,
      VideoDecoder: undefined,
      AudioDecoder: undefined,
    })

    expect(result.videoCodecs).toEqual([MediaCodec.JPEG])
    expect(result.audioCodecs).toEqual([])
  })

  it('rejects HEVC 4:4:4 when rendered pixels show NV12/4:2:0 chroma downsampling', async () => {
    const isConfigSupported = vi.fn(async (cfg: VideoDecoderConfig) => ({
      supported: cfg.codec.startsWith('hvc1') || cfg.codec.startsWith('avc1'),
    }))
    // Adjacent pixels collapsed to near-identical chroma (NV12 downsampling).
    const downsampledPixels = new Uint8ClampedArray([128, 128, 128, 255, 130, 127, 129, 255])

    const result = await probeMediaCodecs({
      isSecureContext: true,
      VideoDecoder: { isConfigSupported },
      verifyHevc444RenderedPixels: async () => downsampledPixels,
    })

    expect(result.videoCodecs).not.toContain(MediaCodec.HEVC_444)
    expect(result.videoCodecs).toEqual([
      MediaCodec.H264,
      MediaCodec.H264_CONSTRAINED_BASELINE,
      MediaCodec.JPEG,
    ])
  })

  it('advertises HEVC 4:4:4 when rendered pixels preserve alternating 1-pixel chroma', async () => {
    const isConfigSupported = vi.fn(async (_config: VideoDecoderConfig) => ({ supported: true }))
    // Alternating red (255, 0, 0) and cyan (0, 255, 255) pixels preserve 4:4:4 chroma.
    const sharpPixels = new Uint8ClampedArray([255, 0, 0, 255, 0, 255, 255, 255])

    const result = await probeMediaCodecs({
      isSecureContext: true,
      VideoDecoder: { isConfigSupported },
      AudioDecoder: { isConfigSupported: vi.fn(async () => ({ supported: true })) },
      verifyHevc444RenderedPixels: async () => sharpPixels,
    })

    expect(result.videoCodecs).toEqual([
      MediaCodec.HEVC_444,
      MediaCodec.AV1,
      MediaCodec.H264,
      MediaCodec.H264_CONSTRAINED_BASELINE,
      MediaCodec.JPEG,
    ])
    expect(result.audioCodecs).toEqual([AudioCodec.OPUS])
    // The decoder configures exactly what the probe asked for.
    expect(isConfigSupported.mock.calls).toEqual(result.videoCodecs.filter(usesVideoDecoder).map(codec => [videoDecoderConfig(codec)]))
  })

  afterEach(() => vi.unstubAllGlobals())

  it.each([true, false])('checks default HEVC output when chroma preservation is %s', async (sharp) => {
    const fake = createFakeMediaRuntime()
    const drawImage = vi.fn()
    const getImageData = vi.fn(() => ({
      data: sharp
        ? new Uint8ClampedArray([255, 55, 0, 255, 0, 144, 255, 255])
        : new Uint8ClampedArray([128, 128, 128, 255, 129, 129, 129, 255]),
    }))
    vi.stubGlobal('isSecureContext', true)
    vi.stubGlobal('EncodedVideoChunk', fake.runtime.EncodedVideoChunk)
    const Decoder = fake.runtime.VideoDecoder!
    vi.stubGlobal('VideoDecoder', class extends Decoder {
      static override async isConfigSupported(config: VideoDecoderConfig) {
        return { supported: config.codec.startsWith('hvc1') }
      }
    })
    vi.stubGlobal('OffscreenCanvas', class {
      getContext() {
        return { drawImage, getImageData }
      }
    })

    const result = await probeMediaCodecs()
    expect(fake.decodedChunks).toHaveLength(1)
    expect(fake.decodedChunks[0]?.type).toBe('key')
    expect(drawImage).toHaveBeenCalledOnce()
    expect(getImageData).toHaveBeenCalledWith(0, 0, 2, 1)
    expect(result.videoCodecs).toEqual(sharp ? [MediaCodec.HEVC_444, MediaCodec.JPEG] : [MediaCodec.JPEG])
    fake.assertAllClosed()
    expect(fake.closedDecoders).toBe(1)
  })

  it('evaluates hasPreservedChroma444 boundaries cleanly', () => {
    expect(hasPreservedChroma444(null)).toBe(false)
    expect(hasPreservedChroma444(new Uint8ClampedArray([255, 0, 0, 255]))).toBe(false)
    expect(hasPreservedChroma444(new Uint8ClampedArray([255, 0, 0, 255, 0, 255, 255, 255]))).toBe(true)
    expect(hasPreservedChroma444(new Uint8ClampedArray([120, 120, 120, 255, 130, 125, 118, 255]))).toBe(false)
  })
})
