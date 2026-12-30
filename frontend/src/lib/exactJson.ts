import { scanNumber, scanString, skipWhitespace } from './jsonFormat'

/**
 * A number whose text JavaScript would change, such as `1234567890123456789`, `1e999`, or `1.50`.
 *
 * The value that `JSON.rawJSON` gives cannot stand in its place. It is a frozen object, and a store of Solid copies such
 * an object, so `JSON.stringify` writes `{"rawJSON":"…"}`. A store leaves the instances of a class as they are.
 */
export class JsonNumber {
  constructor(readonly text: string) {}

  /**
   * `JSON.stringify` writes the text of the number. An engine without `JSON.rawJSON` (before Chrome 114, Firefox 135,
   * and Safari 18.4) writes it in quotes, so each digit still shows.
   */
  toJSON(): unknown {
    return (JSON as { rawJSON?: (text: string) => unknown }).rawJSON?.(this.text) ?? this.text
  }
}

/** The first letter of a marked text says what it is. So a text cannot look like a number, whatever it says. */
const TEXT_MARK = 's'
const NUMBER_MARK = 'n'

/**
 * Valid JSON text with a mark at the start of each value that is a text, and with a marked text in place of each number
 * that JavaScript would change. Undefined when it has no such number.
 */
function markNumbers(text: string): string | undefined {
  const parts: string[] = []
  let copied = 0
  let hasNumber = false
  let i = 0
  while (i < text.length) {
    if (text[i] === '"') {
      const end = scanString(text, i)
      // A text before a colon is the key of a member.
      if (text[skipWhitespace(text, end)] !== ':') {
        parts.push(text.slice(copied, i), `"${TEXT_MARK}`)
        copied = i + 1
      }
      i = end
    }
    else if (/[-\d]/.test(text[i]!)) {
      const end = scanNumber(text, i)
      const number = text.slice(i, end)
      if (String(Number(number)) !== number) {
        parts.push(text.slice(copied, i), `"${NUMBER_MARK}${number}"`)
        copied = end
        hasNumber = true
      }
      i = end
    }
    else {
      i++
    }
  }
  return hasNumber
    ? parts.join('') + text.slice(copied)
    : undefined
}

/** The value that a part of a marked text stands for. */
function unmarked(_key: string, part: unknown): unknown {
  if (typeof part !== 'string')
    return part
  return part.startsWith(NUMBER_MARK)
    ? new JsonNumber(part.slice(NUMBER_MARK.length))
    : part.slice(TEXT_MARK.length)
}

/**
 * `JSON.parse` that loses no digit: it gives a `JsonNumber` for each number that JavaScript does not write as the text
 * does. Every other value is the usual one. Use it for a value that a view writes again.
 */
export function parseExactJson(text: string): unknown {
  // It throws for a text that is no JSON, so the marks need no such check.
  const value: unknown = JSON.parse(text)
  const marked = markNumbers(text)
  return marked === undefined
    ? value
    : JSON.parse(marked, unmarked)
}
