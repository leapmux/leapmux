/**
 * Shared length-prefix framing for multiplexed channel WebSocket frames
 * (and the same BE-uint32 layout used by userevents).
 *
 * Wire format: [4 bytes big-endian length][payload].
 * Encode lives next to decode so a framing change cannot desync send vs receive.
 */

import { CORRELATION_ID_BYTES, LENGTH_PREFIX_BYTES } from '~/generated/contracts/wire'

const textEncoder = new TextEncoder()

/** Prefix `payload` with its big-endian length. */
export function frameBytes(payload: Uint8Array): Uint8Array {
  const buf = new Uint8Array(LENGTH_PREFIX_BYTES + payload.length)
  new DataView(buf.buffer).setUint32(0, payload.length)
  buf.set(payload, LENGTH_PREFIX_BYTES)
  return buf
}

/** Bind the complete ChannelMessage envelope except its ciphertext. */
export function frameAssociatedData(channelId: string, flags: number): Uint8Array {
  const channel = textEncoder.encode(channelId)
  const out = new Uint8Array(4 + channel.length)
  new DataView(out.buffer).setUint32(0, flags)
  out.set(channel, 4)
  return out
}

/**
 * The plaintext of one channel frame: the correlation id, and then the chunk. The
 * id is inside the ciphertext, so the Hub cannot pair a request with its response.
 */
export function framePlaintext(correlationId: bigint, chunk: Uint8Array): Uint8Array {
  const out = new Uint8Array(CORRELATION_ID_BYTES + chunk.length)
  new DataView(out.buffer).setBigUint64(0, correlationId)
  out.set(chunk, CORRELATION_ID_BYTES)
  return out
}

/** The reverse of framePlaintext. Throws when the plaintext holds no complete id. */
export function splitFramePlaintext(plaintext: Uint8Array): { correlationId: bigint, chunk: Uint8Array } {
  if (plaintext.length < CORRELATION_ID_BYTES)
    throw new Error(`the frame holds ${plaintext.length} bytes and no complete correlation id`)
  return {
    correlationId: new DataView(plaintext.buffer, plaintext.byteOffset).getBigUint64(0),
    chunk: plaintext.subarray(CORRELATION_ID_BYTES),
  }
}

export type UnframeFailure
  = | { kind: 'short', length: number }
    | { kind: 'mismatch', declared: number, actual: number }

/**
 * Strip a length prefix. Returns the payload view (zero-copy subarray) or a
 * structured failure — callers log; never throw on a framing violation.
 */
export function unframeBytes(buf: Uint8Array): { ok: true, payload: Uint8Array } | { ok: false, failure: UnframeFailure } {
  if (buf.length < LENGTH_PREFIX_BYTES) {
    return {
      ok: false,
      failure: { kind: 'short', length: buf.length },
    }
  }
  const declared = new DataView(buf.buffer, buf.byteOffset).getUint32(0)
  const actual = buf.length - LENGTH_PREFIX_BYTES
  if (declared !== actual) {
    return {
      ok: false,
      failure: { kind: 'mismatch', declared, actual },
    }
  }
  return {
    ok: true,
    payload: buf.subarray(LENGTH_PREFIX_BYTES),
  }
}
