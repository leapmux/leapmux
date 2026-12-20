// Both 1×1 GIFs have the same header and length. The still image carries
// a comment in the space that the animation uses for its second frame.
export const stillGif = 'R0lGODlhAQABAIAAAAAAAP///yH+UHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4ACH5BAAKAAAALAAAAAABAAEAAAICRAEAIf4TeHh4eHh4eHh4eHh4eHh4eHh4eAA7'
export const animatedGif = 'R0lGODlhAQABAIAAAAAAAP///yH+UHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4ACH5BAAKAAAALAAAAAABAAEAAAICRAEAIfkEAAoAAAAsAAAAAAEAAQAAAgJMAQA7'

/** Repeat the two frames on a larger logical screen without scaling their pixels. */
export function repeatedGif(width: number, height: number, repetitions: number) {
  const gif = Uint8Array.from(atob(animatedGif), c => c.charCodeAt(0))
  // The first graphic control extension starts the two-frame sequence.
  const start = gif.findIndex((byte, i) => byte === 0x21 && gif[i + 1] === 0xF9)
  const frames = gif.subarray(start, -1)
  const bytes = new Uint8Array(start + frames.length * repetitions + 1)
  bytes.set(gif.subarray(0, start))
  const view = new DataView(bytes.buffer)
  view.setUint16(6, width, true)
  view.setUint16(8, height, true)
  for (let i = 0; i < repetitions; i++)
    bytes.set(frames, start + i * frames.length)
  bytes[bytes.length - 1] = 0x3B
  return bytes
}
