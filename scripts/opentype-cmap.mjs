// Reads which characters an OpenType or TrueType font holds. Hugo draws the title of a social preview card with one font
// and no fallback, so scripts/site-translations.mjs checks each title against its font.

/** The code points that the `cmap` table of a font maps to a glyph. */
export function fontCharacters(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  const tables = view.getUint16(4)
  let cmap = 0
  for (let i = 0; i < tables; i++) {
    const record = 12 + i * 16
    if (String.fromCharCode(...bytes.subarray(record, record + 4)) === 'cmap')
      cmap = view.getUint32(record + 8)
  }
  if (!cmap)
    throw new Error('the font has no cmap table')
  const characters = new Set()
  for (let i = 0; i < view.getUint16(cmap + 2); i++)
    addSubtable(view, cmap + view.getUint32(cmap + 4 + i * 8 + 4), characters)
  if (!characters.size)
    throw new Error('the font has no cmap subtable of format 4 or 12')
  return characters
}

function addSubtable(view, start, characters) {
  const format = view.getUint16(start)
  if (format === 12) {
    for (let i = 0; i < view.getUint32(start + 12); i++) {
      const group = start + 16 + i * 12
      const [first, last, glyph] = [0, 4, 8].map(offset => view.getUint32(group + offset))
      for (let code = first; code <= last; code++) {
        if (glyph + code - first)
          characters.add(code)
      }
    }
  }
  if (format === 4) {
    const size = view.getUint16(start + 6)
    const [ends, starts, deltas, offsets] = [
      14,
      16 + size,
      16 + size * 2,
      16 + size * 3,
    ].map(offset => start + offset)
    for (let i = 0; i < size; i += 2) {
      const last = view.getUint16(ends + i)
      const first = view.getUint16(starts + i)
      const offset = view.getUint16(offsets + i)
      for (let code = first; code <= last && code !== 0xFFFF; code++) {
        const glyph = offset
          ? view.getUint16(offsets + i + offset + (code - first) * 2)
          : code + view.getUint16(deltas + i)
        if (glyph & 0xFFFF)
          characters.add(code)
      }
    }
  }
}
