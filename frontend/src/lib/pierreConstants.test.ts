import { cutLineLength, DEFAULT_COLLAPSED_CONTEXT_THRESHOLD, DIFFS_TAG_NAME } from '@pierre/diffs'
import { describe, expect, it } from 'vitest'
import { stripAnsiPrefix } from './ansiControls'
import {
  canUsePierreWorkerPool,
  cutPierrePlainLine,
  formatPierrePlainLine,
  PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
  PIERRE_DIFFS_TAG_NAME,
  PIERRE_TOKENIZE_MAX_LINE_LENGTH,
  sanitizePierreLine,
} from './pierreConstants'

describe('pierreConstants', () => {
  it('matches @pierre/diffs DIFFS_TAG_NAME, collapsed-context threshold, and strips embedded line breaks', () => {
    expect(PIERRE_DIFFS_TAG_NAME).toBe(DIFFS_TAG_NAME)
    expect(PIERRE_COLLAPSED_CONTEXT_THRESHOLD).toBe(DEFAULT_COLLAPSED_CONTEXT_THRESHOLD)
    expect(sanitizePierreLine('a\r\nb\nc\rd')).toBe('abcd')
    expect(canUsePierreWorkerPool()).toBe(true)
  })

  it('truncates lines over the limit without splitting UTF-16 surrogate pairs', () => {
    expect(cutPierrePlainLine('')).toEqual({ text: '', cut: false })

    const exact = 'a'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH)
    expect(cutPierrePlainLine(exact)).toEqual({ text: exact, cut: false })

    const over = `${exact}tail`
    expect(cutPierrePlainLine(over)).toEqual({ text: exact, cut: true })

    // Place a 2-unit surrogate pair straddling the cut boundary (indices 999..1000).
    const emoji = '😀'
    expect(emoji).toHaveLength(2)
    const straddling = `${'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH - 1)}${emoji}end`
    const res = cutPierrePlainLine(straddling)
    expect(res.cut).toBe(true)
    expect(res.text).toBe('x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH - 1))

    // A complete surrogate pair ending at index 999 (low surrogate at limit - 1) stays intact.
    const completePairAtEdge = `${'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH - 2)}${emoji}end`
    expect(cutPierrePlainLine(completePairAtEdge)).toEqual({
      text: `${'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH - 2)}${emoji}`,
      cut: true,
    })

    // Non-positive and NaN limits disable cutting, matching Pierre's FileRenderer/DiffHunksRenderer.
    expect(cutPierrePlainLine('', 0)).toEqual({ text: '', cut: false })
    expect(cutPierrePlainLine('abc', 0)).toEqual({ text: 'abc', cut: false })
    expect(cutPierrePlainLine('', -5)).toEqual({ text: '', cut: false })
    expect(cutPierrePlainLine('abc', -5)).toEqual({ text: 'abc', cut: false })
    expect(cutPierrePlainLine('', Number.NaN)).toEqual({ text: '', cut: false })
    expect(cutPierrePlainLine('abc', Number.NaN)).toEqual({ text: 'abc', cut: false })
  })

  it('matches @pierre/diffs cutLineLength across boundaries, surrogate pairs, and disabled limits', () => {
    const emoji = '😀'
    const limits = [
      10,
      PIERRE_TOKENIZE_MAX_LINE_LENGTH,
      0,
      -5,
      Number.NaN,
      Number.POSITIVE_INFINITY,
    ]
    const samples = [
      '',
      'short',
      'a'.repeat(10),
      'a'.repeat(11),
      `${'x'.repeat(9)}${emoji}end`,
      `${'x'.repeat(8)}${emoji}end`,
      'b'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH),
      `${'b'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH)}tail`,
      `${'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH - 1)}${emoji}end`,
      `${'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH - 2)}${emoji}end`,
    ]

    for (const limit of limits) {
      // Mirrors FileRenderer.getLineCutLength / DiffHunksRenderer.getLineCutLength.
      const effectiveLimit = limit > 0
        ? limit
        : Number.POSITIVE_INFINITY
      for (const sample of samples) {
        const pierreCut = cutLineLength(sample, effectiveLimit)
        const pierreCutWithLf = cutLineLength(`${sample}\n`, effectiveLimit)
        expect(pierreCutWithLf).toBe(pierreCut)
        const expected = pierreCut === undefined
          ? { text: sample, cut: false }
          : {
              text: sample.slice(0, pierreCut),
              cut: true,
            }
        expect(cutPierrePlainLine(sample, limit)).toEqual(expected)
      }
    }
  })

  it('formats plain and ANSI lines using raw-length cutting before optional prefix stripping', () => {
    const esc = String.fromCharCode(27)
    // Non-ANSI path delegates directly to cutPierrePlainLine.
    expect(formatPierrePlainLine('short', 10)).toEqual({ text: 'short', cut: false })
    expect(formatPierrePlainLine('0123456789tail', 10)).toEqual({ text: '0123456789', cut: true })
    expect(formatPierrePlainLine('0123456789tail', Number.POSITIVE_INFINITY)).toEqual({ text: '0123456789tail', cut: false })

    // ANSI under raw limit: strips escapes without cutting.
    const shortAnsi = `${esc}[31mhello${esc}[0m`
    expect(formatPierrePlainLine(shortAnsi, 100, stripAnsiPrefix)).toEqual({ text: 'hello', cut: false })

    // ANSI over raw limit (20) but visible text under 20: still flags `cut: true` to match Pierre LineCuts.
    const rawOverVisibleUnder = `${esc}[31mabcd${esc}[0m${esc}[32mefgh${esc}[0m`
    expect(rawOverVisibleUnder.length).toBeGreaterThan(20)
    expect(formatPierrePlainLine(rawOverVisibleUnder, 20, stripAnsiPrefix)).toEqual({ text: 'abcdefgh', cut: true })

    // ANSI over raw limit and visible text also over limit: truncates visible output to cut length.
    const bothOver = `${esc}[31m${'a'.repeat(15)}${esc}[0m${'b'.repeat(15)}`
    expect(formatPierrePlainLine(bothOver, 20, stripAnsiPrefix)).toEqual({
      text: `${'a'.repeat(15)}${'b'.repeat(5)}`,
      cut: true,
    })

    // Disabled limit (Infinity / 0 / NaN) strips ANSI without cutting.
    expect(formatPierrePlainLine(bothOver, Number.POSITIVE_INFINITY, stripAnsiPrefix)).toEqual({
      text: `${'a'.repeat(15)}${'b'.repeat(15)}`,
      cut: false,
    })
    expect(formatPierrePlainLine(bothOver, 0, stripAnsiPrefix)).toEqual({
      text: `${'a'.repeat(15)}${'b'.repeat(15)}`,
      cut: false,
    })
    expect(formatPierrePlainLine(bothOver, Number.NaN, stripAnsiPrefix)).toEqual({
      text: `${'a'.repeat(15)}${'b'.repeat(15)}`,
      cut: false,
    })
  })
})
