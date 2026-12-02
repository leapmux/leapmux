/**
 * FNV-1a 32-bit digest, hex-encoded. Not cryptographic — used to shrink
 * long cache keys (virtualizer height keys, render-cache inputs) where a
 * collision merely degrades to the pre-cache behavior rather than
 * corrupting anything user-visible.
 */
export function fnv1a32Hex(s: string): string {
  let hash = 0x811C9DC5
  for (let i = 0; i < s.length; i++) {
    hash ^= s.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193)
  }
  return (hash >>> 0).toString(16).padStart(8, '0')
}

/**
 * Dual 32-bit FNV-1a digest (64 bits, base-36 encoded) for content caches
 * (`@pierre/diffs` `fileCache` and `diffCache`) where a collision would serve
 * the wrong rendered AST.
 */
export function dualFnv1a32(s: string): string {
  let h1 = 0x811C_9DC5
  let h2 = 0x0100_0193
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i)
    h1 ^= c
    h1 = Math.imul(h1, 0x0100_0193)
    h2 ^= c ^ (i & 0xFF)
    h2 = Math.imul(h2, 0x85EB_CA6B)
  }
  return `${(h1 >>> 0).toString(36)}-${(h2 >>> 0).toString(36)}`
}
