/**
 * Finds the first byte of terminal output that prints a character.
 *
 * Everything before it only moves the cursor, erases, or sets a mode or a color.
 */

const BEL = 0x07
const CAN = 0x18
const SUB = 0x1A
const ESC = 0x1B
const SPACE = 0x20
const DEL = 0x7F

/** What the bytes belong to. A `string` is the text of an OSC, DCS, SOS, PM, or APC sequence. */
type State = 'ground' | 'escape' | 'csi' | 'string'

/** The bytes after ESC that start a text, which prints nothing: `]`, `P`, `X`, `^`, and `_`. */
const STRING_STARTS = new Set(Array.from(']PX^_', char => char.charCodeAt(0)))
const CSI_START = '['.charCodeAt(0)

/**
 * Return a function that gives the index of the first printed byte of a chunk,
 * or -1. The function keeps its place in a sequence that continues in the next
 * chunk, so call it with each chunk in order.
 */
export function createPrintedByteFinder(): (chunk: Uint8Array) => number {
  let state: State = 'ground'

  /** The state after `byte`, or undefined when `byte` prints. */
  const next = (byte: number): State | undefined => {
    if (byte === ESC)
      return 'escape'
    if (byte === CAN || byte === SUB)
      return 'ground'
    switch (state) {
      case 'ground':
        return byte < SPACE || byte === DEL
          ? 'ground'
          : undefined
      case 'escape':
        if (byte === CSI_START)
          return 'csi'
        if (STRING_STARTS.has(byte))
          return 'string'
        // An intermediate byte, as in `ESC ( B`, or a control inside the sequence.
        return byte < 0x30
          ? 'escape'
          : 'ground'
      case 'csi':
        return byte >= 0x40 && byte < DEL
          ? 'ground'
          : 'csi'
      case 'string':
        return byte === BEL
          ? 'ground'
          : 'string'
    }
  }

  return (chunk) => {
    for (const [index, byte] of chunk.entries()) {
      const following = next(byte)
      if (following === undefined)
        return index
      state = following
    }
    return -1
  }
}
