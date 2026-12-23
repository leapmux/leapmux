import { describe, expect, it } from 'vitest'
import { applyCaretStep, canMoveCaret, describeCaretSteps, turnAtEachStop, typeAtEachStop, typeOnTheWay, visibleLine } from './codeSpanCaret'

/** The line at the end of the scenario. */
function finalLine({ content, steps }: ReturnType<typeof typeAtEachStop>[number]): string {
  return steps.reduce(applyCaretStep, `${content}^`)
}

describe('applyCaretStep', () => {
  it.each([
    ['ArrowLeft', 'a|b|c^', 'a|b|^c'],
    ['ArrowLeft', 'a|b|^c', 'a|b^|c'],
    ['ArrowRight', 'a^|b|c', 'a|^b|c'],
    ['ArrowRight', '^🙂|b|', '🙂^|b|'],
    ['ArrowLeft', '|🙂^|', '|^🙂|'],
  ] as const)('moves over one character or boundary for %s at %s', (press, before, after) => {
    expect(applyCaretStep(before, { press })).toBe(after)
  })

  it('types before the caret, also a replacement pattern', () => {
    expect(applyCaretStep('a|b^|c', { type: '$&x' })).toBe('a|b$&x^|c')
  })
})

describe('canMoveCaret', () => {
  it.each([
    ['ArrowLeft', '^a|b|', false],
    ['ArrowLeft', '|^b|', false],
    ['ArrowLeft', 'a^|b|', true],
    ['ArrowRight', '|b|^', false],
    ['ArrowRight', '|b^|', true],
  ] as const)('answers for %s at %s', (key, line, expected) => {
    expect(canMoveCaret(line, key)).toBe(expected)
  })
})

describe('visibleLine', () => {
  it('hides the side of the boundary on which the caret is', () => {
    expect(visibleLine('a|b^|c')).toEqual({ content: 'a|b|c', beforeCaret: 'ab' })
    expect(visibleLine('a|b|^c')).toEqual({ content: 'a|b|c', beforeCaret: 'ab' })
  })
})

describe('caret scenarios', () => {
  it('reaches each stop of a line from both ends', () => {
    const lines = typeAtEachStop('XY').filter(({ content }) => content === 'a|bc|').map(finalLine)
    const stops = [
      'a|bc|XY^',
      'a|bcXY^|',
      'a|bXY^c|',
      'a|XY^bc|',
      'aXY^|bc|',
      'XY^a|bc|',
    ]
    expect(lines).toEqual([
      ...stops,
      ...stops.slice(0, -1).reverse(),
    ])
  })

  it('returns to the same stop after a turn', () => {
    const turned = turnAtEachStop('XY').filter(({ content }) => content === '|a|').map(finalLine)
    expect(turned).toEqual(['|aXY^|', '|XY^a|', '|aXY^|', '|a|XY^'])
  })

  it('types at each stop on the way in both directions', () => {
    const lines = typeOnTheWay('XY').filter(({ content }) => content === '|a|').map(finalLine)
    expect(lines).toEqual(['|^XYaXY|XY', '|XYaXY|XY^'])
  })

  it('lists the steps up to a count', () => {
    const scenario = {
      content: 'a|b|',
      steps: [
        { press: 'ArrowLeft' },
        { type: 'X' },
        { type: 'Y' },
      ],
    } as const
    expect(describeCaretSteps({
      ...scenario,
      steps: [...scenario.steps],
    }, 2)).toBe('a|b|^ ArrowLeft "X"')
  })
})
