import { describe, expect, it } from 'vitest'
import {
  EXPANDED_TEXT_DISPLAY_CHAR_LIMIT,
  EXPANDED_TEXT_DISPLAY_LINE_LIMIT,
  limitTextForDisplay,
  limitTextLinesForDisplay,
  TEXT_DISPLAY_LINE_CHAR_LIMIT,
} from './safeTextDisplay'

describe('safe text display', () => {
  it('keeps a small value unchanged', () => {
    expect(limitTextForDisplay('first\nsecond')).toEqual({ text: 'first\nsecond', limited: false })
  })

  it('keeps the start and end when it limits total characters', () => {
    const result = limitTextForDisplay(`start-${'x'.repeat(200)}-end`, { maxChars: 80, maxLineChars: 80 })

    expect(result.limited).toBe(true)
    expect(result.text).toContain('start-')
    expect(result.text).toContain('-end')
    expect(result.text).toContain('content omitted from display')
    expect(result.text.length).toBeLessThanOrEqual(80)
  })

  it('limits one line without removing its end', () => {
    const result = limitTextForDisplay(`start-${'x'.repeat(200)}-end`, { maxChars: 1_000, maxLineChars: 40 })

    expect(result.limited).toBe(true)
    expect(result.text).toContain('start-')
    expect(result.text).toContain('-end')
    expect(result.text.length).toBeLessThanOrEqual(40)
  })

  it('keeps the first and last lines when it limits the line count', () => {
    const text = Array.from({ length: 2_000 }, (_, index) => `line-${index}`).join('\n')
    const result = limitTextForDisplay(text, { maxChars: 100_000, maxLineChars: 100, maxLines: 100 })

    expect(result.limited).toBe(true)
    expect(result.text).toContain('line-0')
    expect(result.text).toContain('line-1999')
    expect(result.text).toContain('lines omitted from display')
    expect(result.text.split('\n').length).toBeLessThanOrEqual(101)
  })

  it('limits the line count only past the maximum', () => {
    const limits = { maxChars: 1_000, maxLineChars: 100, maxLines: 3 }

    expect(limitTextForDisplay('a\nb\nc', limits)).toEqual({ text: 'a\nb\nc', limited: false })
    expect(limitTextForDisplay('a\nb\nc\nd', limits)).toEqual({
      text: 'a\nb\n… lines omitted from display …\nd',
      limited: true,
    })
  })

  it('does not split a surrogate pair at either retained edge', () => {
    const result = limitTextForDisplay(`start${'x'.repeat(30)}😀${'y'.repeat(30)}end`, { maxChars: 40, maxLineChars: 40 })

    expect(result.text).not.toContain('\uFFFD')
    expect(() => new TextEncoder().encode(result.text)).not.toThrow()
  })
})

describe('limitTextLinesForDisplay', () => {
  it('accepts up to the default 16,384-line cap and limits past it', () => {
    expect(EXPANDED_TEXT_DISPLAY_LINE_LIMIT).toBe(16_384)
    expect(EXPANDED_TEXT_DISPLAY_CHAR_LIMIT).toBe(1024 * 1024)

    const atLimit = Array.from({ length: EXPANDED_TEXT_DISPLAY_LINE_LIMIT }, (_, index) => ({
      num: index + 1,
      text: 'a',
    }))
    const within = limitTextLinesForDisplay(atLimit)
    expect(within.limited).toBe(false)
    expect(within.lines).toHaveLength(EXPANDED_TEXT_DISPLAY_LINE_LIMIT)

    const pastLimit = [
      ...atLimit,
      { num: EXPANDED_TEXT_DISPLAY_LINE_LIMIT + 1, text: 'a' },
    ]
    const capped = limitTextLinesForDisplay(pastLimit)
    expect(capped.limited).toBe(true)
    expect(capped.lines).toHaveLength(EXPANDED_TEXT_DISPLAY_LINE_LIMIT)
  })

  it('limits lines past the default 1 MiB character budget', () => {
    const lineText = 'x'.repeat(TEXT_DISPLAY_LINE_CHAR_LIMIT)
    const lines = Array.from({ length: 260 }, (_, index) => ({
      num: index + 1,
      text: lineText,
    }))
    const result = limitTextLinesForDisplay(lines)
    expect(result.limited).toBe(true)
    expect(result.text.length).toBeLessThanOrEqual(EXPANDED_TEXT_DISPLAY_CHAR_LIMIT)
    expect(result.lines.length).toBeLessThan(lines.length)
  })
})
