// Type declarations for scripts/build-ico.mjs, whose sources are plain .mjs: the frontend test
// that reads the frames of a generated ICO imports icoFrameSizes through this file.

/** Wraps raw PNG images in one ICO container. Each frame states the pixel size it draws at. */
export function buildIco(frames: Array<{ png: Uint8Array, size: number }>): Uint8Array

/** The pixel size of each frame of an ICO, in directory order. The width byte encodes 256 as zero. */
export function icoFrameSizes(ico: Uint8Array): number[]
