import { describe, expect, it } from 'vitest'
import { createRedrawFinder } from './shellRedraw'

const bytes = (text: string) => new TextEncoder().encode(text)

describe('createRedrawFinder', () => {
  it.each([
    ['zsh', '\r\r\x1B[A\x1B[A\x1B[0m\x1B[27m\x1B[24m\x1B[J', 'prompt'],
    ['bash', '\r\x1B[K\r\x1B[A\x1B[K', '\r> command'],
    ['fish', '\r\x1B[A\r\x1B[K', '\x1B]133;A;click_events=1\x1B\\prompt\r\n> \x1B[J'],
    ['a program that erases line by line on its way up', '\x1B[2K\x1B[1A\x1B[2K', '\x1B[Gframe'],
    ['a prompt that starts with a color and a character outside ASCII', '\r\x1B[J', '\x1B[44m❯'],
  ])('finds the end of the erasure in the redraw of %s', (_name, erasure, prompt) => {
    expect(createRedrawFinder()(bytes(erasure + prompt))).toBe(bytes(erasure).length)
  })

  it.each([
    ['the echo of a key', 'k'],
    ['the echo of a key that also erases a suggestion', 'k\x1B[K'],
    ['a key after a suggestion', '\x1B[90mcommand\x1B[39m\x1B[7D\x1B[Kk'],
    ['a carriage return without an erasure', '\r50%'],
    ['a repaint from a row of the screen', '\r\x1B[5;1H\x1B[Jtext'],
    ['an erasure without a character', '\r\x1B[A\x1B[J'],
    ['a title that names the sequences', '\x1B]0;\r[A[J\x07k'],
    ['a sequence without its end', '\r\x1B['],
    ['nothing', ''],
  ])('finds no redraw in %s', (_name, output) => {
    expect(createRedrawFinder()(bytes(output))).toBeUndefined()
  })

  it.each([
    ['a line of output', 'line\r\n'],
    ['an output that a prompt follows', '\r\nline\r\n\r\x1B[J> '],
  ])('sees that %s leaves the prompt', (_name, output) => {
    expect(createRedrawFinder()(bytes(output))).toBe('new-line')
  })

  it('takes a line break after the erasure for a part of the prompt', () => {
    expect(createRedrawFinder()(bytes('\r\x1B[Jfirst line\r\n> '))).toBe(4)
  })

  it('keeps its place between chunks', () => {
    for (const [first, second, index] of [
      ['\r\x1B[A\x1B[J', '> ', 0],
      ['\r\x1B[A\x1B', '[J> ', 2],
      ['\r\x1B[A', '\x1B[J> ', 3],
      ['k', '\r\x1B[J> ', 4],
    ] as const) {
      const find = createRedrawFinder()
      expect(find(bytes(first))).toBeUndefined()
      expect(find(bytes(second)), JSON.stringify(first)).toBe(index)
    }
  })
})
