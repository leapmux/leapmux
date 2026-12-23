import type { CipherStateLike } from '~/lib/noise'
import { frameAssociatedData, framePlaintext, splitFramePlaintext } from '~/lib/channelFraming'

/** Encrypt one chunk of a message the way an endpoint of a channel does. */
export function sealFrame(cipher: Pick<CipherStateLike, 'encrypt'>, channelId: string, correlationId: number | bigint, flags: number, chunk: Uint8Array): Uint8Array {
  return cipher.encrypt(frameAssociatedData(channelId, flags), framePlaintext(BigInt(correlationId), chunk))
}

/** Decrypt one frame the way an endpoint of a channel does. Call it once for each frame, in wire order. */
export function openFrame(cipher: Pick<CipherStateLike, 'decrypt'>, frame: { channelId: string, flags: number, ciphertext: Uint8Array }): { correlationId: bigint, chunk: Uint8Array } {
  return splitFramePlaintext(cipher.decrypt(frameAssociatedData(frame.channelId, frame.flags), frame.ciphertext))
}
