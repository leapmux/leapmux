import { MAX_ARTIFACT_RASTER_DIMENSION, MAX_ARTIFACT_RASTER_PIXELS, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { sniffRasterImageMime } from '~/lib/fileType'
import { sniffImageDimensionsFromBytes } from '~/lib/imageDimensions'

const rasterMediaTypes = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
])
export function isArtifactRasterMediaType(mediaType: string): boolean {
  return rasterMediaTypes.has(mediaType)
}

const maxAnimationFrames = 120
const maxAnimationFramePixels = 4 * MAX_ARTIFACT_RASTER_PIXELS

function pngFrameCount(view: DataView): number {
  let declared: number | undefined
  let frames = 0
  for (let offset = 8; offset + 12 <= view.byteLength;) {
    const size = view.getUint32(offset)
    const tag = view.getUint32(offset + 4)
    const next = offset + 12 + size
    if (next > view.byteLength)
      break
    if (tag === 0x6163_544C) { // acTL
      if (declared !== undefined || size !== 8)
        return Infinity
      declared = view.getUint32(offset + 8)
      if (declared === 0 || declared > maxAnimationFrames)
        return Infinity
    }
    if (tag === 0x6663_544C) { // fcTL
      if (size !== 26 || ++frames > maxAnimationFrames)
        return Infinity
    }
    if (tag === 0x4944_4154 && declared === undefined) // IDAT
      return 1
    if (tag === 0x4945_4E44) { // IEND
      return declared === frames && frames > 0
        ? Math.max(2, frames)
        : Infinity
    }
    offset = next
  }
  return Infinity
}

function gifFrameCount(bytes: Uint8Array): number {
  const colorTableBytes = (flags: number) => flags & 0x80
    ? 3 * (1 << ((flags & 7) + 1))
    : 0
  let offset = 13 + colorTableBytes(bytes[10] ?? 0)
  let frames = 0
  while (offset < bytes.length) {
    const marker = bytes[offset++]
    if (marker === 0x3B) // Trailer.
      return frames || Infinity
    if (marker === 0x2C) { // Image descriptor, optional color table and LZW code size.
      if (offset + 10 > bytes.length || ++frames > maxAnimationFrames)
        return Infinity
      offset += 10 + colorTableBytes(bytes[offset + 8]!)
    }
    else if (marker === 0x21) { // Extension label.
      offset++
    }
    else {
      return Infinity
    }
    // Both extension and image data use length-prefixed sub-blocks.
    while (offset < bytes.length) {
      const size = bytes[offset++]!
      if (size === 0)
        break
      offset += size
    }
  }
  return Infinity
}

function webpFrameCount(view: DataView): number {
  if (view.byteLength < 20 || view.getUint32(4, true) !== view.byteLength - 8)
    return Infinity
  const extended = view.getUint32(12) === 0x5650_3858 // VP8X
  if (!extended || (view.byteLength > 20 && (view.getUint8(20) & 2) === 0))
    return 1
  let frames = 0
  let offset = 12
  while (offset + 8 <= view.byteLength) {
    const tag = view.getUint32(offset)
    const size = view.getUint32(offset + 4, true)
    if (tag === 0x414E_4D46 && (size < 16 || ++frames > maxAnimationFrames)) // ANMF
      return Infinity
    offset += 8 + size + (size % 2)
  }
  return offset === view.byteLength && frames > 0
    ? Math.max(2, frames)
    : Infinity
}

export function withinRasterLimits(width: number, height: number): boolean {
  return width >= 1 && height >= 1 && width <= MAX_ARTIFACT_RASTER_DIMENSION
    && height <= MAX_ARTIFACT_RASTER_DIMENSION && width * height <= MAX_ARTIFACT_RASTER_PIXELS
}

export function inspectArtifactRaster(bytes: Uint8Array, mediaType?: string) {
  if (bytes.byteLength > MAX_ARTIFACT_SOURCE_BYTES)
    return undefined
  const sniffed = sniffRasterImageMime(bytes)
  const resolved = mediaType || sniffed
  if (!resolved || !isArtifactRasterMediaType(resolved) || sniffed !== resolved)
    return undefined
  const dimensions = sniffImageDimensionsFromBytes(bytes)
  if (dimensions === null || !withinRasterLimits(dimensions.width, dimensions.height))
    return undefined

  const header = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  let frames = 1
  switch (resolved) {
    case 'image/png':
      frames = pngFrameCount(header)
      break
    case 'image/gif':
      frames = gifFrameCount(bytes)
      break
    case 'image/webp':
      frames = webpFrameCount(header)
      break
  }
  return {
    bytes,
    mediaType: resolved,
    dimensions,
    animated: frames > 1,
    canPlay: frames <= maxAnimationFrames && frames * dimensions.width * dimensions.height <= maxAnimationFramePixels,
  }
}

export type InspectedArtifactRaster = NonNullable<ReturnType<typeof inspectArtifactRaster>>
