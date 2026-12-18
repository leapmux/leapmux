import { Buffer } from 'node:buffer'
import { gzipSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import { connectEndOfStream, connectFrame, takeConnectFrames } from './connectFrames'
import { descend, encodeStringField } from './protobufWire'

describe('connectFrame', () => {
  it('writes a flag byte and a big-endian length before the payload', () => {
    const frame = connectFrame(new TextEncoder().encode('abc'))
    expect([...frame]).toEqual([0, 0, 0, 0, 3, 0x61, 0x62, 0x63])
  })

  it('marks the end of stream and carries the trailers as JSON', () => {
    const frame = connectEndOfStream()
    expect(frame[0]).toBe(0x02)
    expect(new TextDecoder().decode(frame.subarray(5))).toBe('{}')
  })
})

describe('takeConnectFrames', () => {
  it('preserves the compression flag and the actual gzip payload', () => {
    const prompt = encodeStringField(1, 'A compressed prompt.')
    const compressed = new Uint8Array(gzipSync(prompt))
    const { frames, rest } = takeConnectFrames(connectFrame(compressed, 0x01))
    expect(frames).toEqual([
      { flags: 0x01, payload: compressed },
    ])
    expect(rest.byteLength).toBe(0)
  })

  it('keeps ordinary message and end flags distinct in a mixed stream', () => {
    const message = encodeStringField(1, 'The native parent prompt.')
    const trailers = new TextEncoder().encode('{"error":{"code":"internal"}}')
    const { frames } = takeConnectFrames(new Uint8Array(Buffer.concat([
      connectFrame(message),
      connectFrame(trailers, 0x02),
    ])))
    expect(frames).toEqual([
      { flags: 0, payload: message },
      { flags: 0x02, payload: trailers },
    ])
  })

  it('retains a compressed frame flag after a partial header or payload', () => {
    const payload = new Uint8Array(gzipSync(encodeStringField(1, 'The actual compressed child prompt.')))
    const whole = connectFrame(payload, 0x01)
    for (const cut of [1, 4, 5, whole.byteLength - 1]) {
      const first = takeConnectFrames(whole.subarray(0, cut))
      expect(first.frames).toHaveLength(0)
      const next = takeConnectFrames(new Uint8Array(Buffer.concat([
        first.rest,
        whole.subarray(cut),
      ])))
      expect(next.frames).toEqual([
        { flags: 0x01, payload },
      ])
      expect(next.rest.byteLength).toBe(0)
    }
  })

  it('keeps an empty message payload distinct from the end of the stream', () => {
    const empty = new Uint8Array()
    const { frames } = takeConnectFrames(new Uint8Array(Buffer.concat([
      connectFrame(empty),
      connectFrame(empty, 0x02),
    ])))
    expect(frames).toEqual([
      { flags: 0, payload: empty },
      { flags: 0x02, payload: empty },
    ])
  })

  it('splits several frames out of one buffer', () => {
    const buffer = Buffer.concat([
      connectFrame(encodeStringField(1, 'a')),
      connectFrame(encodeStringField(1, 'b')),
    ])
    const { frames, rest } = takeConnectFrames(new Uint8Array(buffer))
    expect(frames).toHaveLength(2)
    expect(rest.byteLength).toBe(0)
  })

  // One frame can arrive in several TCP segments.
  // An incomplete header must not supply an incorrect payload length.
  it('keeps a partial header and a partial payload for the next chunk', () => {
    const whole = connectFrame(encodeStringField(1, 'hello'))
    for (const cut of [1, 3, 5, whole.byteLength - 1]) {
      const { frames, rest } = takeConnectFrames(whole.subarray(0, cut))
      expect(frames, `a frame cut at ${cut} bytes is not complete`).toHaveLength(0)
      expect(rest.byteLength).toBe(cut)
    }
  })

  it('reassembles a frame split across two chunks', () => {
    const whole = connectFrame(encodeStringField(1, 'hello'))
    const first = takeConnectFrames(whole.subarray(0, 6))
    const joined = Buffer.concat([
      first.rest,
      whole.subarray(6),
    ])
    const { frames } = takeConnectFrames(new Uint8Array(joined))
    expect(frames).toHaveLength(1)
    expect(new TextDecoder().decode(descend(frames[0]!.payload, [1])!)).toBe('hello')
  })
})
