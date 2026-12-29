import { Decompress } from 'fzstd'

// fzstd allocates the history window before the first callback and accepts
// concatenated frames. Check the window and the end of the single frame
// before decoding so that a second header cannot bypass the limit.
function frameSize(data: Uint8Array, limit: number): number {
  if (data.length < 5)
    throw new Error('Invalid zstd frame header')
  const view = new DataView(data.buffer, data.byteOffset, data.byteLength)
  const flags = view.getUint8(4)
  const singleSegment = (flags & 0x20) !== 0
  const sizeFlag = flags >>> 6
  // The encoder writes a known content size and uses no dictionary.
  if (view.getUint32(0, true) !== 0xFD2FB528 || (flags & 0x1B) !== 0 || (!singleSegment && !sizeFlag) || sizeFlag === 3)
    throw new Error('Invalid zstd frame header')

  let offset = 5
  if (!singleSegment) {
    const descriptor = view.getUint8(offset++)
    const base = 2 ** (10 + (descriptor >>> 3))
    if (base + (base / 8) * (descriptor & 7) > limit)
      throw new Error('The zstd window exceeds the message limit')
  }
  const size = sizeFlag === 0
    ? view.getUint8(offset)
    : sizeFlag === 1 ? view.getUint16(offset, true) + 256 : view.getUint32(offset, true)
  if (!size || size > limit)
    throw new Error('Invalid decompressed message size')
  offset += 1 << sizeFlag

  // A run-length block stores one byte regardless of its expanded length.
  for (;;) {
    const header = view.getUint16(offset, true) | (view.getUint8(offset + 2) << 16)
    const type = (header >>> 1) & 3
    if (type === 3)
      throw new Error('Invalid zstd block type')
    offset += 3 + (type === 1 ? 1 : header >>> 3)
    if (header & 1)
      break
  }
  const checksumBytes = (flags & 4) ? 4 : 0
  if (offset + checksumBytes !== data.byteLength)
    throw new Error('Invalid zstd frame length')
  return size
}

export function decompressZstdFrame(data: Uint8Array, limit: number): Uint8Array {
  const bytes = new Uint8Array(frameSize(data, limit))
  let offset = 0
  const decoder = new Decompress((part) => {
    bytes.set(part, offset)
    offset += part.length
  })
  decoder.push(data, true)
  if (offset !== bytes.length)
    throw new Error('The decoded size differs from the zstd frame header')
  return bytes
}
