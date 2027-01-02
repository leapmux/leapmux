import { AudioCodec, MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { base64ToUint8Array } from '~/lib/base64'
import { videoDecoderConfig } from './codecs'

// ---------------------------------------------------------------------------
// Runtime media codec capability probe
//
// Detects supported WebCodecs video/audio decoders once and caches the result.
// - Plain HTTP (non-secure context) or missing VideoDecoder falls back to JPEG.
// - HEVC 4:4:4 is advertised ONLY after both `VideoDecoder.isConfigSupported`
//   and a rendered-pixel alternating-chroma verification confirm true 4:4:4
//   output (rejecting WKWebView NV12 4:2:0 downsampling).
// ---------------------------------------------------------------------------

export interface CodecProbeRuntime {
  isSecureContext?: boolean | undefined
  VideoDecoder?: Pick<typeof VideoDecoder, 'isConfigSupported'> | undefined
  AudioDecoder?: Pick<typeof AudioDecoder, 'isConfigSupported'> | undefined
  /**
   * Optional verification callback returning rendered RGBA pixels for a 2x1
   * alternating-chroma HEVC 4:4:4 test pattern `[r0, g0, b0, a0, r1, g1, b1, a1]`.
   * Defaults to the browser WebCodecs + canvas probe; injectable for unit tests.
   */
  verifyHevc444RenderedPixels?: (() => Promise<Uint8ClampedArray | null>) | undefined
}

export interface MediaCodecProbeResult {
  videoCodecs: MediaCodec[]
  audioCodecs: AudioCodec[]
}

const OPUS_CONFIG: AudioDecoderConfig = {
  codec: 'opus',
  sampleRate: 48_000,
  numberOfChannels: 2,
}

/**
 * Check whether two adjacent pixels from an alternating-chroma pattern kept
 * distinct chroma values rather than being averaged by 4:2:0/NV12 downsampling.
 * A true 4:4:4 1-pixel alternating red/cyan (or high-contrast chroma) pair
 * retains strong per-pixel channel separation (> 100 delta), whereas 4:2:0
 * chroma subsampling collapses adjacent chroma samples toward identical values.
 */
export function hasPreservedChroma444(pixels: Uint8ClampedArray | null): boolean {
  if (pixels === null || pixels.length < 8)
    return false
  const dr = Math.abs((pixels[0] ?? 0) - (pixels[4] ?? 0))
  const dg = Math.abs((pixels[1] ?? 0) - (pixels[5] ?? 0))
  const db = Math.abs((pixels[2] ?? 0) - (pixels[6] ?? 0))
  // Require strong chroma separation across at least two color channels.
  const distinctChannels = Number(dr >= 80) + Number(dg >= 80) + Number(db >= 80)
  return distinctChannels >= 2
}

// One original 64x64 Annex B IDR. Every row has constant luma and alternating
// Cb/Cr samples (16/240, 240/16), encoded by x265 as 8-bit 4:4:4.
const HEVC_444_SAMPLE
  = 'AAAAAUABDAH//wQIAAADAJ4oAAADAAAeugJAAAAAAUIBAQQIAAADAJ4oAAADAAAekAQQILLdSSZXNQICAQQAAAMABAAAAwAEIAAA'
    + 'AAFEAcFwMGARIAAAASgBrwa45XuWNPH/qed3b/AwcHWeNvpHgPwf1NwvX7L8H0fuHFQlSe9OeeDgki5YfAzMMTV+qz3f8/FO2J5H'
    + '7sJAgf7viZa7FD1A2PfsuRoKftpvlGfWvdn633zDmy+V7u/DUKy3ko3ihoFjotcvApsxxivIc1QjuNL0j/EKZv5o10DH/lbmVWKe'
    + 'Hyii85m8wGcNru6+QRGZx6AoespbczHYCdlED/t3+MLPUvA/T/kbOSD82YLItuPJzHU+g6ygt5pV2r2TfYH6DXw+vX9kPs2uFWw1'
    + '63KaVwIRg/Vio+bM/lobx/RwKY15uJ2y8ren/y3/e2dpVuGEtos2waCuWwUuzAIDV4mg7dQQNNvzajpQxRtRRsC9qFr/tdvBfA0f'
    + 'ggJNLiQNfUg1OthM+m5Z5KDgknRS+BYW0R9I1CjLdXj/9ag+55e4ECwcvL/4x/0IMscmoZFX1B813Zh0wSOkLCXmQ9F23w0re4Uc'
    + 'ulJxpiFIiS9ubV0nsd//jL/RUW9t8Jm+TdiqCkYYolFvFiZ1SS4WyRIMHMsnA7p1CIl5Y/VHdlBwUrdcD9P+RxFCvQxe3HQHNN33'
    + '+m8foXvTnnh2v73/Yn+cQGaZkd1Vx/R04H6f8jPiK9qJUYqMdDhB161PwIej9d5E5nbj6kLyPGIFSjTKKcHWo+khmg6F4BhOF0hd'
    + 'AMHCG6e3Q0WrELbdzQL9pBkHo9gfdZBH/QDEEGfwfteA7hIOOyANpfCy4/JTkdaR2p3DnjvE7WvmI3FPpv7dpjLf5O3PHq+0zs+b'
    + 'kHN2VIOYOr5H63VV2UHBeO2l6hFYkYRfEgykIZefUQh9WY1LubPNsRfbBF2nhoPU8NKNyMz8hUX176YnJLAOGNBQSCCQOFaaXx7k'
    + 'MiXyPAZs+2TFTxJwST4igGtVIEzN8aNeBRPCtXZJPOEEIGIoLksPDI7yJgZ9j40emP5tGu3t80864Gpsu8xBw0k6sdnYTh0TDJBZ'
    + 'i+olm5TB1nY0TyVFnsO0h9044dvy2DoCXKH+2fyQNBs4LA5dqIF1zrTIBGFXnLlmbFMHImEGZ/sTH4LkACd1/lhV8dnplSaEqPbj'
    + '+Wu5GwxaNmFlaHpVdVZWN57TR7+sBqslK7nDMTA5rXkiUARhWkQEkA=='

async function defaultVerifyHevc444RenderedPixels(): Promise<Uint8ClampedArray | null> {
  if (typeof EncodedVideoChunk !== 'function' || typeof VideoDecoder !== 'function')
    return null
  let decoder: VideoDecoder | undefined
  let pixels: Uint8ClampedArray | null = null
  let failed = false
  try {
    const size = 64
    const surface = typeof OffscreenCanvas === 'function'
      ? new OffscreenCanvas(size, size)
      : typeof document === 'undefined' ? undefined : document.createElement('canvas')
    if (!surface)
      return null
    surface.width = size
    surface.height = size
    const context = surface.getContext('2d', { willReadFrequently: true })
    if (!context || !('getImageData' in context))
      return null
    decoder = new VideoDecoder({
      output: (frame) => {
        try {
          context.drawImage(frame, 0, 0)
          pixels = context.getImageData(0, 0, 2, 1).data
        }
        catch {
          failed = true
        }
        finally {
          frame.close()
        }
      },
      error: () => { failed = true },
    })
    decoder.configure({ ...videoDecoderConfig(MediaCodec.HEVC_444), codedWidth: size, codedHeight: size })
    decoder.decode(new EncodedVideoChunk({
      type: 'key',
      timestamp: 0,
      data: new Uint8Array(base64ToUint8Array(HEVC_444_SAMPLE)),
    }))
    await decoder.flush()
    return failed ? null : pixels
  }
  catch {
    return null
  }
  finally {
    if (decoder && decoder.state !== 'closed')
      decoder.close()
  }
}

async function isVideoConfigSupported(
  decoder: Pick<typeof VideoDecoder, 'isConfigSupported'>,
  config: VideoDecoderConfig,
): Promise<boolean> {
  try {
    const support = await decoder.isConfigSupported(config)
    return support?.supported === true
  }
  catch {
    return false
  }
}

async function isAudioConfigSupported(
  decoder: Pick<typeof AudioDecoder, 'isConfigSupported'>,
  config: AudioDecoderConfig,
): Promise<boolean> {
  try {
    const support = await decoder.isConfigSupported(config)
    return support?.supported === true
  }
  catch {
    return false
  }
}

let cachedProbe: Promise<MediaCodecProbeResult> | null = null

export function resetCodecProbeCacheForTests(): void {
  cachedProbe = null
}

async function runProbe(runtime?: CodecProbeRuntime): Promise<MediaCodecProbeResult> {
  const isSecure = runtime?.isSecureContext ?? (typeof globalThis.isSecureContext === 'boolean' ? globalThis.isSecureContext : false)
  const videoDecoder = runtime?.VideoDecoder ?? (typeof globalThis.VideoDecoder === 'function' ? globalThis.VideoDecoder : undefined)
  const audioDecoder = runtime?.AudioDecoder ?? (typeof globalThis.AudioDecoder === 'function' ? globalThis.AudioDecoder : undefined)

  const videoCodecs: MediaCodec[] = []
  const audioCodecs: AudioCodec[] = []

  if (isSecure && videoDecoder) {
    if (await isVideoConfigSupported(videoDecoder, videoDecoderConfig(MediaCodec.HEVC_444))) {
      const verifier = runtime?.verifyHevc444RenderedPixels ?? defaultVerifyHevc444RenderedPixels
      const pixels = await verifier().catch(() => null)
      if (hasPreservedChroma444(pixels))
        videoCodecs.push(MediaCodec.HEVC_444)
    }
    for (const codec of [MediaCodec.AV1, MediaCodec.H264, MediaCodec.H264_CONSTRAINED_BASELINE] as const) {
      if (await isVideoConfigSupported(videoDecoder, videoDecoderConfig(codec)))
        videoCodecs.push(codec)
    }
  }

  // JPEG is always supported as the universal fallback (including plain-HTTP LAN).
  videoCodecs.push(MediaCodec.JPEG)

  if (isSecure && audioDecoder && await isAudioConfigSupported(audioDecoder, OPUS_CONFIG)) {
    audioCodecs.push(AudioCodec.OPUS)
  }

  return { videoCodecs, audioCodecs }
}

/**
 * Probe the video and audio codecs that this browser can decode. Caches the result for the default
 * browser runtime; passing an explicit `runtime` bypasses the module cache for tests.
 */
export function probeMediaCodecs(runtime?: CodecProbeRuntime): Promise<MediaCodecProbeResult> {
  if (runtime !== undefined)
    return runProbe(runtime)
  if (cachedProbe === null)
    cachedProbe = runProbe()
  return cachedProbe
}
