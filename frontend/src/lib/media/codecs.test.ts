import { describe, expect, it } from 'vitest'
import { MediaCodec, StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'
import { stillMimeType, usesVideoDecoder } from './codecs'

describe('usesVideoDecoder', () => {
  it.each([
    [MediaCodec.H264, true],
    [MediaCodec.H264_CONSTRAINED_BASELINE, true],
    [MediaCodec.HEVC_444, true],
    [MediaCodec.AV1, true],
    [MediaCodec.JPEG, false],
    [MediaCodec.UNSPECIFIED, false],
    [999 as MediaCodec, false],
  ])('answers for codec %s with %s', (codec, expected) => {
    expect(usesVideoDecoder(codec)).toBe(expected)
  })
})

describe('stillMimeType', () => {
  it.each([
    [StillImageFormat.PNG, 'image/png'],
    [StillImageFormat.JPEG, 'image/jpeg'],
    [StillImageFormat.UNSPECIFIED, 'image/png'],
  ])('maps format %s to %s', (format, expected) => {
    expect(stillMimeType(format)).toBe(expected)
  })
})
