import { bytesToHex } from '@noble/hashes/utils.js'
import { describe, expect, it } from 'vitest'
import { frameAssociatedData, frameBytes, framePlaintext, splitFramePlaintext, unframeBytes } from './channelFraming'

describe('channelFraming', () => {
  it('round-trips a payload through frameBytes and unframeBytes', () => {
    const payload = new Uint8Array([1, 2, 3, 4, 5])
    const framed = frameBytes(payload)
    expect(framed).toHaveLength(9)
    const result = unframeBytes(framed)
    expect(result.ok).toBe(true)
    if (result.ok)
      expect([...result.payload]).toEqual([1, 2, 3, 4, 5])
  })

  it('rejects a buffer shorter than the length prefix', () => {
    const result = unframeBytes(new Uint8Array([0, 0, 1]))
    expect(result).toEqual({
      ok: false,
      failure: { kind: 'short', length: 3 },
    })
  })

  it('rejects a length-mismatched frame', () => {
    const framed = frameBytes(new Uint8Array([1, 2]))
    // Corrupt the declared length.
    new DataView(framed.buffer).setUint32(0, 99)
    const result = unframeBytes(framed)
    expect(result).toEqual({
      ok: false,
      failure: { kind: 'mismatch', declared: 99, actual: 2 },
    })
  })

  it('accepts an empty payload', () => {
    const framed = frameBytes(new Uint8Array(0))
    const result = unframeBytes(framed)
    expect(result.ok).toBe(true)
    if (result.ok)
      expect(result.payload).toHaveLength(0)
  })
})

describe('frameAssociatedData', () => {
  it.each([
    {
      name: 'channel and MORE',
      channelId: 'abc',
      flags: 1,
      want: '00000001616263',
    },
    {
      name: 'channel and LAST',
      channelId: 'abc',
      flags: 2,
      want: '00000002616263',
    },
    {
      name: 'out-of-spec flags',
      channelId: '',
      flags: 9,
      want: '00000009',
    },
    {
      name: 'empty channel id',
      channelId: '',
      flags: 0,
      want: '00000000',
    },
  ])('encodes $name', ({ channelId, flags, want }) => {
    expect(bytesToHex(frameAssociatedData(channelId, flags))).toBe(want)
  })
})

describe('framePlaintext', () => {
  it.each([
    {
      name: 'an id and a chunk',
      correlationId: 5n,
      chunk: [1, 2],
      want: '00000000000000050102',
    },
    {
      name: 'the largest uint64',
      correlationId: 0xFFFFFFFFFFFFFFFFn,
      chunk: [],
      want: 'ffffffffffffffff',
    },
  ])('encodes $name, and splits it again', ({ correlationId, chunk, want }) => {
    const plaintext = framePlaintext(correlationId, Uint8Array.from(chunk))
    expect(bytesToHex(plaintext)).toBe(want)
    // A decrypt can return a view into a larger buffer.
    const view = Uint8Array.from([0xAA, ...plaintext]).subarray(1)
    expect(splitFramePlaintext(view)).toEqual({
      correlationId,
      chunk: Uint8Array.from(chunk),
    })
  })

  it('refuses a plaintext that holds no complete id', () => {
    expect(() => splitFramePlaintext(new Uint8Array(7))).toThrow('no complete correlation id')
  })
})
