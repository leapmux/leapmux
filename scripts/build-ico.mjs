import { Buffer } from 'node:buffer'

// Wraps raw PNG images in one ICO container.
// ICO format: header (6 bytes) + one directory entry (16 bytes) per frame + the PNG data of
// each frame. A reader picks the frame whose size it draws.
export function buildIco(frames) {
  if (frames.length === 0)
    throw new Error('buildIco: an ICO needs at least one frame')
  for (const { size } of frames) {
    if (size < 1 || size > 256)
      throw new Error(`buildIco: frame size ${size} does not fit the one-byte size field`)
  }
  const directoryBytes = 6 + 16 * frames.length
  const header = Buffer.alloc(directoryBytes)
  header.writeUInt16LE(0, 0) // reserved
  header.writeUInt16LE(1, 2) // type: ICO
  header.writeUInt16LE(frames.length, 4) // image count
  let offset = directoryBytes
  frames.forEach(({ png, size }, index) => {
    const entry = 6 + index * 16
    header[entry] = size < 256
      ? size
      : 0 // width (0 = 256)
    header[entry + 1] = size < 256
      ? size
      : 0 // height (0 = 256)
    header[entry + 2] = 0 // color palette
    header[entry + 3] = 0 // reserved
    header.writeUInt16LE(1, entry + 4) // color planes
    header.writeUInt16LE(32, entry + 6) // bits per pixel
    header.writeUInt32LE(png.length, entry + 8) // image size
    header.writeUInt32LE(offset, entry + 12) // image data offset
    offset += png.length
  })
  return Buffer.concat([
    header,
    ...frames.map(frame => frame.png),
  ])
}

// The pixel size of each frame of an ICO, in directory order. The one-byte width field encodes
// 256 as zero.
export function icoFrameSizes(ico) {
  if (ico.length < 6 || ico.readUInt16LE(0) !== 0 || ico.readUInt16LE(2) !== 1)
    throw new Error('icoFrameSizes: not an ICO container')
  const count = ico.readUInt16LE(4)
  if (count === 0 || ico.length < 6 + 16 * count)
    throw new Error('icoFrameSizes: truncated directory')
  const sizes = []
  for (let index = 0; index < count; index++) {
    const width = ico[6 + index * 16]
    sizes.push(width === 0
      ? 256
      : width)
  }
  return sizes
}
