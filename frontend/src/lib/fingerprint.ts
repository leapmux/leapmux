import { sha256 } from '@noble/hashes/sha2.js'
import { bytesToHex, hexToBytes } from '@noble/hashes/utils.js'

/** Return the lowercase hexadecimal SHA-256 digest of a public key bundle. */
export function keyFingerprintHex(publicKeyHex: string): string {
  return bytesToHex(sha256(hexToBytes(publicKeyHex)))
}
