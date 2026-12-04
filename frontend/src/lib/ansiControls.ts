const ESC = '\x1B'
const BEL = '\x07'

export function containsAnsi(text: string): boolean {
  let index = text.indexOf(ESC)
  while (index !== -1) {
    const introducer = text[index + 1]
    if (introducer === '[' || introducer === ']' || isSingleCharEscapeFinal(introducer))
      return true
    index = text.indexOf(ESC, index + 1)
  }
  return false
}

function skipCsi(text: string, index: number): number {
  for (let i = index; i < text.length; i++) {
    const code = text.charCodeAt(i)
    if (code >= 0x40 && code <= 0x7E)
      return i + 1
  }
  return text.length
}

function skipControlString(text: string, index: number, allowBell: boolean): number {
  for (let i = index; i < text.length; i++) {
    if (allowBell && text[i] === BEL)
      return i + 1
    if (text[i] === ESC && text[i + 1] === '\\')
      return i + 2
  }
  return text.length
}

function isSingleCharEscapeFinal(char: string | undefined): boolean {
  if (char === undefined)
    return false
  const code = char.charCodeAt(0)
  return code >= 0x40 && code <= 0x5F
}

function endOfEscape(text: string, index: number): number | undefined {
  const introducer = text[index + 1]
  switch (introducer) {
    case '[': return skipCsi(text, index + 2)
    case ']': return skipControlString(text, index + 2, true)
    case 'P':
    case 'X':
    case '^':
    case '_': return skipControlString(text, index + 2, false)
    default: return isSingleCharEscapeFinal(introducer)
      ? index + 2
      : undefined
  }
}

export function stripUnsupportedAnsiControls(text: string): string {
  let result = ''
  for (let i = 0; i < text.length;) {
    if (text[i] !== ESC) {
      result += text[i]
      i++
      continue
    }

    const end = endOfEscape(text, i)
    if (end !== undefined) {
      if (text[i + 1] === '[' && text[end - 1] === 'm')
        result += text.slice(i, end)
      i = end
      continue
    }

    i++
  }
  return result
}

/** Remove ANSI control escapes while preserving the visible text payload. */
export function stripAnsi(text: string): string {
  return stripAnsiPrefix(text, Number.POSITIVE_INFINITY)
}

/**
 * Remove ANSI control escapes and collect at most `maxLength` visible UTF-16
 * code units without scanning the remainder of oversized lines.
 */
export function stripAnsiPrefix(text: string, maxLength: number): string {
  if (!(maxLength > 0))
    return ''
  let result = ''
  for (let offset = 0; offset < text.length && result.length < maxLength;) {
    const chunk = text.slice(offset, offset + (maxLength - result.length))
    const escape = chunk.indexOf(ESC)
    if (escape < 0)
      return result + chunk
    result += chunk.slice(0, escape)
    offset += escape
    const end = endOfEscape(text, offset)
    if (end === undefined) {
      result += ESC
      offset++
    }
    else {
      offset = end
    }
  }
  return result
}
