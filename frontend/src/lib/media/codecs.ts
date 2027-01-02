import { MediaCodec, StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'

// ---------------------------------------------------------------------------
// Media codecs
//
// How each codec of the media protocol maps to the browser. The probe and the
// decoder share it, so the probe asks for exactly what the decoder configures.
// ---------------------------------------------------------------------------

/** A video codec whose frames depend on earlier ones, which `VideoDecoder` decodes. A JPEG frame is an image. */
export type VideoDecoderCodec = Exclude<MediaCodec, MediaCodec.UNSPECIFIED | MediaCodec.JPEG>

// The levels are lower than the ones of a large picture, and they must stay so.
// A browser compares the size of a picture and not its level. But WebKit refuses
// H.264 of level 6.0 at each size, and that is the correct level of a 5K display.
// `MAX_ENCODED_SIDE` in `computer/rust/src/flow.rs` has the measurements.
const CODEC_STRINGS: Record<VideoDecoderCodec, string> = {
  [MediaCodec.H264]: 'avc1.640028',
  [MediaCodec.H264_CONSTRAINED_BASELINE]: 'avc1.42e01f',
  [MediaCodec.HEVC_444]: 'hvc1.4.10.L120.90',
  [MediaCodec.AV1]: 'av01.0.04M.08',
}

/** Whether `VideoDecoder` decodes `codec`. False also for a codec that this build does not know. */
export function usesVideoDecoder(codec: MediaCodec): codec is VideoDecoderCodec {
  return codec in CODEC_STRINGS
}

/** The configuration that decodes a live stream of `codec`. */
export function videoDecoderConfig(codec: VideoDecoderCodec): VideoDecoderConfig {
  return {
    codec: CODEC_STRINGS[codec],
    hardwareAcceleration: 'prefer-hardware',
    optimizeForLatency: true,
  }
}

/** The MIME type of a still patch. A patch without a format is a PNG image. */
export function stillMimeType(format: StillImageFormat): string {
  switch (format) {
    case StillImageFormat.JPEG:
      return 'image/jpeg'
    case StillImageFormat.PNG:
    case StillImageFormat.UNSPECIFIED:
      return 'image/png'
  }
}
