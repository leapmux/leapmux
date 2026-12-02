import { describe, expect, it } from 'vitest'
import { antigravityFinishReport } from './report'

describe('antigravityFinishReport', () => {
  it('reads a text result as Markdown', () => {
    expect(antigravityFinishReport({ result: '**No defect** found.' })).toEqual({ text: '**No defect** found.', format: 'markdown' })
  })

  it('reads a structured result as a JSON code block', () => {
    expect(antigravityFinishReport({
      result: {
        verdict: 'REFUTED',
        reasons: ['guarded'],
      },
    })).toEqual({
      text: '```json\n{\n  "verdict": "REFUTED",\n  "reasons": [\n    "guarded"\n  ]\n}\n```',
      format: 'markdown',
    })
  })

  it.each([
    [0, '0'],
    [false, 'false'],
    [[], '[]'],
  ])('keeps the falsy structured result %j', (result, json) => {
    expect(antigravityFinishReport({ result })).toEqual({ text: `\`\`\`json\n${json}\n\`\`\``, format: 'markdown' })
  })

  it.each([
    ['no result', {}],
    [
      'a null result',
      { result: null },
    ],
    [
      'an empty result',
      { result: '' },
    ],
    [
      'a blank result',
      { result: ' \n ' },
    ],
  ])('states no report for %s', (_name, args) => {
    expect(antigravityFinishReport(args)).toBeUndefined()
  })
})
