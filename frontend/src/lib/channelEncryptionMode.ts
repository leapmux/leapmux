import { NOISE_POST_QUANTUM_PROTOCOL_NAME } from '~/generated/contracts/wire'
import { EncryptionMode } from '~/generated/proto/leapmux/v1/channel_pb'

/** Return the suite label, or reject an unsupported wire mode. */
export function protocolNameForMode(mode: EncryptionMode): string {
  switch (mode) {
    case EncryptionMode.POST_QUANTUM:
      return NOISE_POST_QUANTUM_PROTOCOL_NAME
    default:
      throw new Error(`noise: unsupported encryption mode ${mode}`)
  }
}
