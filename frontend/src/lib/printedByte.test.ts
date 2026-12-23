import { describe, expect, it } from 'vitest'
import { createPrintedByteFinder } from './printedByte'

const bytes = (text: string) => new TextEncoder().encode(text)

describe('createPrintedByteFinder', () => {
  it.each([
    ['nothing', '', 'abc'],
    ['nothing, when it is a space', '', ' '],
    ['a carriage return, when it is outside ASCII', '\r', '❯'],
    ['the erasure of zsh', '\r\r\x1B[A\x1B[A\x1B[0m\x1B[27m\x1B[24m\x1B[J', 'prompt'],
    ['the erasure of bash', '\r\x1B[K\r\x1B[A\x1B[K\r', '> '],
    ['a private mode', '\x1B[?2004h', '$'],
    ['a character set', '\x1B(B', '$'],
    ['a title that ends with BEL', '\x1B]0;title\x07', '$'],
    ['a title that ends with ST', '\x1B]0;title\x1B\\', '$'],
    ['a prompt mark and a device query', '\x1B]133;A\x07\x1BP+q544e\x1B\\', '$'],
    ['a sequence that CAN ends', '\x1B[3\x18', 'x'],
    ['line breaks, a tab, and DEL', '\r\n\t\x7F', 'x'],
  ])('finds the first printed byte after %s', (_name, before, printed) => {
    expect(createPrintedByteFinder()(bytes(before + printed))).toBe(bytes(before).length)
  })

  it.each([
    ['nothing', ''],
    ['controls alone', '\r\x1B[A\x1B[J'],
    ['a sequence without its end', '\x1B[3'],
    ['a title without its end', '\x1B]0;title'],
  ])('finds no printed byte in %s', (_name, text) => {
    expect(createPrintedByteFinder()(bytes(text))).toBe(-1)
  })

  it('keeps its place when a sequence continues in the next chunk', () => {
    for (const [first, second, index] of [
      ['\x1B', '[2Kx', 3],
      ['\x1B[2', 'Kx', 1],
      ['\x1B]0;ti', 'tle\x07x', 4],
      ['\x1B]0;title\x1B', '\\x', 1],
    ] as const) {
      const find = createPrintedByteFinder()
      expect(find(bytes(first))).toBe(-1)
      expect(find(bytes(second)), JSON.stringify(first)).toBe(index)
    }
  })
})
