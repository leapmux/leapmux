import { constants, zstdCompressSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import { DEFAULT_MAX_MESSAGE_SIZE } from '~/generated/contracts/wire'
import { decompressZstdFrame } from './zstd'

describe('decompressZstdFrame', () => {
  it('decodes multiple blocks at the output limit and checks for a complete trailer', () => {
    const input = new Uint8Array(DEFAULT_MAX_MESSAGE_SIZE).fill(42)
    input[input.length - 1] = 99
    const frame = zstdCompressSync(input, { params: { [constants.ZSTD_c_checksumFlag]: 1 } })
    const decoded = decompressZstdFrame(frame, input.length)
    expect(decoded).toHaveLength(input.length)
    expect(decoded.every((value, index) => value === input[index])).toBe(true)
    expect(() => decompressZstdFrame(frame.subarray(0, -1), input.length)).toThrow('frame length')
    expect(() => decompressZstdFrame(frame, input.length - 1)).toThrow('message size')
  })

  it('refuses a window larger than the limit before decoding', () => {
    // Non-single-segment frame, 2 KiB window, 256 bytes of output.
    const frame = Uint8Array.of(0x28, 0xB5, 0x2F, 0xFD, 0x40, 8, 0, 0, 3, 8, 0, 42)
    expect(decompressZstdFrame(frame, 2048)).toEqual(new Uint8Array(256).fill(42))
    expect(() => decompressZstdFrame(frame, 2047)).toThrow('window')
  })

  it('rejects both short and excess output even with a legal declared size', () => {
    const frame = zstdCompressSync(Uint8Array.of(1, 2, 3))
    expect(decompressZstdFrame(frame, 4)).toEqual(Uint8Array.of(1, 2, 3))
    frame[5] = 0
    expect(() => decompressZstdFrame(frame, 4)).toThrow('Invalid decompressed message size')
    frame[5] = 2
    expect(() => decompressZstdFrame(frame, 4)).toThrow(RangeError)
    frame[5] = 4
    expect(() => decompressZstdFrame(frame, 4)).toThrow('The decoded size differs')
  })

  it('rejects invalid headers and reserved blocks', () => {
    const frame = zstdCompressSync(Uint8Array.of(1))
    frame[6] = 7
    expect(() => decompressZstdFrame(frame, 1)).toThrow('block type')
    frame[0] = 0
    expect(() => decompressZstdFrame(frame, 1)).toThrow('frame header')
  })
})
