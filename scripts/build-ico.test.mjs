import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'bun:test'
import { buildIco, icoFrameSizes } from './build-ico.mjs'

describe('buildIco', () => {
  // Payload stand-ins: the container frames the bytes and never reads them.
  const png = size => Buffer.from(`png-${size}`)

  it('writes one directory entry per frame, in order, with the right offsets', () => {
    const ico = buildIco([
      {
        png: png(16),
        size: 16,
      },
      {
        png: png(32),
        size: 32,
      },
      {
        png: png(48),
        size: 48,
      },
    ])
    expect(ico.readUInt16LE(0)).toBe(0) // reserved
    expect(ico.readUInt16LE(2)).toBe(1) // type: ICO
    expect(ico.readUInt16LE(4)).toBe(3) // image count
    const directoryBytes = 6 + 3 * 16
    for (const [index, size] of [16, 32, 48].entries()) {
      const entry = 6 + index * 16
      expect(ico[entry]).toBe(size) // width
      expect(ico[entry + 1]).toBe(size) // height
      expect(ico.readUInt32LE(entry + 8)).toBe(png(size).length) // bytesInRes
    }
    expect(ico.readUInt32LE(6 + 12)).toBe(directoryBytes)
    expect(ico.readUInt32LE(22 + 12)).toBe(directoryBytes + png(16).length)
    expect(ico.readUInt32LE(38 + 12)).toBe(directoryBytes + png(16).length + png(32).length)
    expect(ico.subarray(directoryBytes).equals(Buffer.concat([
      png(16),
      png(32),
      png(48),
    ]))).toBe(true)
  })

  it('encodes a frame of 256 pixels as zero width and height', () => {
    const ico = buildIco([
      {
        png: png(256),
        size: 256,
      },
    ])
    expect(ico.readUInt16LE(4)).toBe(1)
    expect(ico[6]).toBe(0)
    expect(ico[7]).toBe(0)
  })

  it('rejects an empty list and a size that does not fit one byte', () => {
    expect(() => buildIco([])).toThrow()
    expect(() => buildIco([
      {
        png: png(257),
        size: 257,
      },
    ])).toThrow()
    expect(() => buildIco([
      {
        png: png(0),
        size: 0,
      },
    ])).toThrow()
  })
})

describe('icoFrameSizes', () => {
  const png = size => Buffer.from(`png-${size}`)

  it('reads the frame sizes of a container, in directory order', () => {
    expect(icoFrameSizes(buildIco([
      {
        png: png(16),
        size: 16,
      },
      {
        png: png(32),
        size: 32,
      },
      {
        png: png(48),
        size: 48,
      },
    ]))).toEqual([16, 32, 48])
    expect(icoFrameSizes(buildIco([
      {
        png: png(256),
        size: 256,
      },
      {
        png: png(48),
        size: 48,
      },
    ]))).toEqual([256, 48])
  })

  it('rejects bytes that are no ICO container, an empty count, and a truncated directory', () => {
    expect(() => icoFrameSizes(Buffer.from('not an ico'))).toThrow()
    expect(() => icoFrameSizes(Buffer.alloc(0))).toThrow()
    const ico = buildIco([
      {
        png: png(16),
        size: 16,
      },
    ])
    expect(() => icoFrameSizes(ico.subarray(0, 10))).toThrow()
    const noFrames = Buffer.from(ico)
    noFrames.writeUInt16LE(0, 4)
    expect(() => icoFrameSizes(noFrames)).toThrow()
  })
})
