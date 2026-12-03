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

function skipOsc(text: string, index: number): number {
  for (let i = index; i < text.length; i++) {
    if (text[i] === BEL)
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

export function stripUnsupportedAnsiControls(text: string): string {
  let result = ''
  for (let i = 0; i < text.length;) {
    if (text[i] !== ESC) {
      result += text[i]
      i++
      continue
    }

    const introducer = text[i + 1]
    if (introducer === '[') {
      const end = skipCsi(text, i + 2)
      if (text[end - 1] === 'm')
        result += text.slice(i, end)
      i = end
      continue
    }
    if (introducer === ']') {
      i = skipOsc(text, i + 2)
      continue
    }
    if (isSingleCharEscapeFinal(introducer)) {
      i += 2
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
  const firstEsc = text.indexOf(ESC)
  if (firstEsc === -1) {
    return text.length <= maxLength
      ? text
      : text.slice(0, maxLength)
  }

  let result = ''
  let chunkStart = 0
  let i = firstEsc

  const appendSlice = (end: number): boolean => {
    if (end <= chunkStart)
      return false
    const remaining = maxLength - result.length
    const sliceLen = end - chunkStart
    if (sliceLen >= remaining) {
      result += text.slice(chunkStart, chunkStart + remaining)
      return true
    }
    result += text.slice(chunkStart, end)
    return false
  }

  while (i < text.length) {
    const escIndex = text.indexOf(ESC, i)
    if (escIndex === -1) {
      appendSlice(text.length)
      return result
    }

    const introducer = text[escIndex + 1]
    let nextIndex: number | undefined
    if (introducer === '[')
      nextIndex = skipCsi(text, escIndex + 2)
    else if (introducer === ']')
      nextIndex = skipOsc(text, escIndex + 2)
    else if (isSingleCharEscapeFinal(introducer))
      nextIndex = escIndex + 2

    if (nextIndex !== undefined) {
      if (appendSlice(escIndex))
        return result
      chunkStart = nextIndex
      i = nextIndex
      continue
    }

    // Bare ESC without a recognized introducer stays in the current plain chunk.
    i = escIndex + 1
  }

  appendSlice(text.length)
  return result
}
