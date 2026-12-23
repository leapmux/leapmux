/**
 * Finds the redraw of a shell in terminal output.
 *
 * A shell redraws its prompt in two parts. First it moves the cursor to the start
 * of the prompt and erases what follows. Then it prints the prompt. The echo of a
 * key prints a character without the first part, so it is no redraw.
 */

const BEL = 0x07
const LF = 0x0A
const CR = 0x0D
const CAN = 0x18
const SUB = 0x1A
const ESC = 0x1B
const SPACE = 0x20
const DEL = 0x7F

/** What the bytes belong to. A `string` is the text of an OSC, DCS, SOS, PM, or APC sequence. */
type State = 'ground' | 'escape' | 'csi' | 'string'

const charCodes = (chars: string) => new Set(Array.from(chars, char => char.charCodeAt(0)))
/** The bytes after ESC that start a text, which prints nothing. */
const STRING_STARTS = charCodes(']PX^_')
const CSI_START = '['.charCodeAt(0)
/** The CSI sequences that move the cursor up. */
const CURSOR_UP = charCodes('AF')
/** The CSI sequences that move the cursor to a row of the screen. Such a move counts no rows of the prompt. */
const CURSOR_TO_ROW = charCodes('Hdf')
/** The CSI sequences that erase in the screen or in the line. */
const ERASE = charCodes('JK')

/**
 * What a chunk of output tells about a redraw:
 *
 * - A number: the index in the chunk where the erasure ends. It is 0 when an earlier chunk held the erasure.
 * - `new-line`: the output starts a new line, so the cursor left the prompt, and no redraw of it follows.
 * - `undefined`: nothing yet.
 */
export type RedrawSign = number | 'new-line' | undefined

/**
 * Return a function that looks for the redraw in the chunks of the output, in
 * order. It keeps its place in a sequence that continues in the next chunk.
 */
export function createRedrawFinder(): (chunk: Uint8Array) => RedrawSign {
  let state: State = 'ground'
  // What happened since the last printed character.
  let movedToStart = false
  /** The index after the last erasure. */
  let erasedUntil: number | undefined

  const endCsi = (final: number, index: number) => {
    if (CURSOR_UP.has(final))
      movedToStart = true
    else if (CURSOR_TO_ROW.has(final))
      movedToStart = false
    else if (ERASE.has(final))
      erasedUntil = index + 1
  }

  /** Read a byte outside of a sequence. Return whether it prints. */
  const readGround = (byte: number): boolean => {
    if (byte === CR)
      movedToStart = true
    return byte >= SPACE && byte !== DEL
  }

  const nextState = (byte: number, index: number): State => {
    if (byte === ESC)
      return 'escape'
    if (byte === CAN || byte === SUB)
      return 'ground'
    switch (state) {
      case 'ground':
        return 'ground'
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
        if (byte < 0x40 || byte >= DEL)
          return 'csi'
        endCsi(byte, index)
        return 'ground'
      case 'string':
        return byte === BEL
          ? 'ground'
          : 'string'
    }
  }

  return (chunk) => {
    for (const [index, byte] of chunk.entries()) {
      if (state === 'ground' && byte === LF)
        return 'new-line'
      if (state === 'ground' && readGround(byte)) {
        if (movedToStart && erasedUntil !== undefined)
          return erasedUntil
        movedToStart = false
        erasedUntil = undefined
      }
      state = nextState(byte, index)
    }
    if (erasedUntil !== undefined)
      erasedUntil = 0
    return undefined
  }
}
