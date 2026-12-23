import type { CaretScenario } from './codeSpanCaret'
import { describe, expect, it } from 'vitest'
import { applyCaretStep, ARROW_KEYS, canMoveCaret, describeCaretSteps, touchedCharacter, turnAtEachStop, typeAtEachStop, typeOnTheWay, visibleLine } from './codeSpanCaret'

/** The line at the end of the scenario. */
function finalLine({ content, steps }: CaretScenario): string {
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

describe('touchedCharacter', () => {
  it.each([
    ['a^|b|c', 'before'],
    ['a|^b|c', 'after'],
    ['a|b^|c', 'before'],
    ['a|b|^c', 'after'],
    ['a|b|^', 'after'],
    ['|^b|c', null],
    ['a|b^b|c', null],
    ['a|b|c^', null],
    ['^a|b|', null],
  ] as const)('answers for %s', (line, expected) => {
    expect(touchedCharacter(line)).toBe(expected)
  })
})

describe('caret scenarios', () => {
  it('reaches each stop of a line from both ends', () => {
    const lines = ARROW_KEYS.flatMap(key => typeAtEachStop('XY', key)).filter(({ content }) => content === 'a|bc|').map(finalLine)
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

  it('leaves each step that it skips to another scenario', () => {
    const scenarios = ARROW_KEYS.flatMap(key => typeAtEachStop('XY', key)).filter(({ content }) => content === 'a|bc|')
    const reached = (count: number) => (scenario: CaretScenario) => JSON.stringify(scenario.steps.slice(0, count))
    for (const scenario of scenarios) {
      for (let count = 1; count <= scenario.checkedSteps; count++) {
        const owner = scenarios.find(other => other.checkedSteps === count - 1 && reached(count)(other) === reached(count)(scenario))
        expect(owner, `step ${count} of ${describeCaretSteps(scenario, scenario.steps.length)}`).toBeDefined()
      }
    }
  })

  it('returns to the same stop after a turn', () => {
    const turned = ARROW_KEYS.flatMap(key => turnAtEachStop('XY', key)).filter(({ content }) => content === '|a|').map(finalLine)
    expect(turned).toEqual(['|aXY^|', '|XY^a|', '|aXY^|', '|a|XY^'])
  })

  it('types at each stop on the way in both directions', () => {
    const lines = typeOnTheWay('XY').filter(({ content }) => content === '|a|').map(finalLine)
    expect(lines).toEqual(['|^XYaXY|XY', '|XYaXY|XY^'])
  })

  it('lists the steps up to a count', () => {
    const scenario: CaretScenario = {
      content: 'a|b|',
      steps: [
        { press: 'ArrowLeft' },
        { type: 'X' },
        { type: 'Y' },
      ],
      checkedSteps: 0,
    }
    expect(describeCaretSteps(scenario, 2)).toBe('a|b|^ ArrowLeft "X"')
  })
})
