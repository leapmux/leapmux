import { concatBytes } from './protobufWire'

/** The end-of-stream flag on a Connect frame header. */
const CONNECT_END_OF_STREAM = 0x02

/** One Connect stream frame: a flag byte, a big-endian length, the payload. */
export function connectFrame(payload: Uint8Array, flags = 0): Uint8Array {
  const header = new Uint8Array(5)
  header[0] = flags
  new DataView(header.buffer).setUint32(1, payload.byteLength, false)
  return concatBytes([header, payload])
}

/** The frame that closes a Connect stream, whose payload is the trailers as JSON. */
export function connectEndOfStream(trailers: Record<string, unknown> = {}): Uint8Array {
  return connectFrame(new TextEncoder().encode(JSON.stringify(trailers)), CONNECT_END_OF_STREAM)
}

/** One frame of a Connect stream. */
export interface ConnectFrame {
  flags: number
  payload: Uint8Array
}

/**
 * Split a Connect frame stream into payloads, keeping any partial tail.
 *
 * A reader calls this on every chunk and carries `rest` into the next one: one
 * frame can arrive in several TCP segments, and a length prefix read out of a
 * half-received header would take an arbitrary number as the frame's size.
 */
export function takeConnectFrames(buffer: Uint8Array): { frames: ConnectFrame[], rest: Uint8Array } {
  const frames: ConnectFrame[] = []
  const view = new DataView(buffer.buffer, buffer.byteOffset, buffer.byteLength)
  let at = 0
  while (buffer.byteLength - at >= 5) {
    const length = view.getUint32(at + 1, false)
    if (buffer.byteLength - at - 5 < length)
      break
    frames.push({
      flags: buffer[at]!,
      payload: buffer.subarray(at + 5, at + 5 + length),
    })
    at += 5 + length
  }
  return {
    frames,
    rest: buffer.subarray(at),
  }
}
